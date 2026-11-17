package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"log"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeUpstream answers an SSLRequest with S and then echoes the ClientHello,
// so a test can tell which upstream a connection reached and what it carried.
type fakeUpstream struct {
	addr   string
	hellos chan []byte
}

func startUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	ln := listen(t)
	up := &fakeUpstream{addr: ln.Addr().String(), hellos: make(chan []byte, 8)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go up.serve(c)
		}
	}()
	return up
}

func (up *fakeUpstream) serve(c net.Conn) {
	defer c.Close()
	first := make([]byte, 8)
	if _, err := io.ReadFull(c, first); err != nil {
		return
	}
	if binary.BigEndian.Uint32(first[4:8]) != sslRequestCode {
		return
	}
	if _, err := c.Write([]byte{'S'}); err != nil {
		return
	}
	head := make([]byte, 5)
	if _, err := io.ReadFull(c, head); err != nil {
		return
	}
	recLen := int(binary.BigEndian.Uint16(head[3:5]))
	rest := make([]byte, recLen)
	if _, err := io.ReadFull(c, rest); err != nil {
		return
	}
	hello := append(head, rest...)
	up.hellos <- hello
	_, _ = c.Write(hello)
}

// startRouter runs the routing handler on a loopback listener.
func startRouter(t *testing.T, routing routes) (string, *syncBuffer) {
	t.Helper()
	ln := listen(t)
	buf := &syncBuffer{}
	rt := &router{routes: routing, out: log.New(buf, "", 0)}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go rt.handle(c, nextSeq())
		}
	}()
	return ln.Addr().String(), buf
}

// syncBuffer is a log sink safe to read while the router writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// dial sends an SSLRequest, expects S and returns the connection ready for a
// ClientHello.
func dialSSL(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	req := make([]byte, 8)
	put32(req, 8)
	put32(req[4:], sslRequestCode)
	if _, err := c.Write(req); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if _, err := io.ReadFull(c, reply[:]); err != nil {
		t.Fatalf("no SSLRequest reply: %v", err)
	}
	if reply[0] != 'S' {
		t.Fatalf("got %q, want S", reply[0])
	}
	return c
}

// waitForLog polls the log until it contains want, so a test does not race the
// handler goroutine.
func waitForLog(t *testing.T, buf *syncBuffer, want string) {
	t.Helper()
	for range 100 {
		if strings.Contains(buf.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("log %q never contained %q", buf.String(), want)
}

// expectClosed reads from the connection and fails unless it ends.
func expectClosed(t *testing.T, c net.Conn) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := c.Read(make([]byte, 16))
	if err == nil {
		t.Fatalf("connection still open, read %d bytes", n)
	}
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("connection neither closed nor answered: the router hung")
	}
}

func TestRoutesTwoNamesToTwoUpstreams(t *testing.T) {
	first := startUpstream(t)
	second := startUpstream(t)
	addr, logBuf := startRouter(t, routes{
		"db.one.sibilla.localhost": first.addr,
		"db.two.sibilla.localhost": second.addr,
	})

	for _, tc := range []struct {
		sni      string
		upstream *fakeUpstream
	}{
		{"db.one.sibilla.localhost", first},
		{"db.two.sibilla.localhost", second},
		{"db.two.sibilla.localhost", second},
	} {
		c := dialSSL(t, addr)
		hello := clientHello(tc.sni)
		if _, err := c.Write(hello); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(hello))
		if _, err := io.ReadFull(c, got); err != nil {
			t.Fatalf("%s: no echo through the router: %v", tc.sni, err)
		}
		if !bytes.Equal(got, hello) {
			t.Fatalf("%s: ClientHello changed through the router", tc.sni)
		}
		select {
		case seen := <-tc.upstream.hellos:
			if !bytes.Equal(seen, hello) {
				t.Fatalf("%s: upstream got a different ClientHello", tc.sni)
			}
		default:
			t.Fatalf("%s: the expected upstream saw nothing", tc.sni)
		}
		other := first
		if tc.upstream == first {
			other = second
		}
		select {
		case <-other.hellos:
			t.Fatalf("%s: the wrong upstream got the connection", tc.sni)
		default:
		}
	}

	// Every routed connection is logged with both the name and the choice.
	logged := logBuf.String()
	for _, want := range []string{
		"ClientHello SNI: db.one.sibilla.localhost, upstream " + first.addr,
		"ClientHello SNI: db.two.sibilla.localhost, upstream " + second.addr,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("log %q has no %q", logged, want)
		}
	}
}

func TestUnknownServerNameCloses(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": up.addr})

	c := dialSSL(t, addr)
	if _, err := c.Write(clientHello("db.other.sibilla.localhost")); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "SNI: db.other.sibilla.localhost, no route for this server name")
	select {
	case <-up.hellos:
		t.Fatal("an unknown server name reached an upstream")
	default:
	}
}

func TestMissingServerNameCloses(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": up.addr})

	c := dialSSL(t, addr)
	if _, err := c.Write(clientHello("")); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "ClientHello: no SNI, closing")
}

// A plain startup message must get an ErrorResponse, not a hang and not a
// forwarded connection.
func TestPlainStartupGetsErrorResponse(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": up.addr})

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))

	// A minimal startup message: length, protocol 3.0, terminator.
	startup := make([]byte, 9)
	put32(startup, 9)
	put32(startup[4:], protocolVersion3)
	if _, err := c.Write(startup); err != nil {
		t.Fatal(err)
	}

	head := make([]byte, 5)
	if _, err := io.ReadFull(c, head); err != nil {
		t.Fatalf("no ErrorResponse: %v", err)
	}
	if head[0] != 'E' {
		t.Fatalf("got message type %q, want E", head[0])
	}
	body := make([]byte, int(binary.BigEndian.Uint32(head[1:5]))-4)
	if _, err := io.ReadFull(c, body); err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte(tlsRequired)) {
		t.Fatalf("ErrorResponse %q does not say TLS is required", body)
	}
	if !bytes.Contains(body, []byte("SFATAL")) || !bytes.Contains(body, []byte("C28000")) {
		t.Fatalf("ErrorResponse %q is missing the severity or SQLSTATE", body)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "plain startup (protocol 3.0), closing: "+tlsRequired)
}

// Direct TLS has no SSLRequest to answer, so it is logged and closed.
func TestDirectTlsIsLoggedAndClosed(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": up.addr})

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	hello := clientHello("db.one.sibilla.localhost")
	if _, err := c.Write(hello); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "TLS ClientHello without SSLRequest (direct TLS), closing")
	select {
	case <-up.hellos:
		t.Fatal("a direct-TLS hello reached an upstream")
	default:
	}
}

// An upstream that refuses TLS is logged and closed, never silently downgraded.
func TestUpstreamRefusingTlsCloses(t *testing.T) {
	ln := listen(t)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		first := make([]byte, 8)
		if _, err := io.ReadFull(c, first); err != nil {
			return
		}
		_, _ = c.Write([]byte{'N'})
	}()

	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": ln.Addr().String()})
	c := dialSSL(t, addr)
	if _, err := c.Write(clientHello("db.one.sibilla.localhost")); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "upstream "+ln.Addr().String()+" refused TLS, closing")
}

func TestRoutesFlagParsing(t *testing.T) {
	r := routes{}
	if err := r.Set("db.one.sibilla.localhost=127.0.0.1:15432"); err != nil {
		t.Fatal(err)
	}
	if got := r["db.one.sibilla.localhost"]; got != "127.0.0.1:15432" {
		t.Fatalf("got %q", got)
	}
	if err := r.Set("db.one.sibilla.localhost=127.0.0.1:1"); err == nil {
		t.Error("a duplicate server name was accepted")
	}
	for _, bad := range []string{"db.one.sibilla.localhost", "=127.0.0.1:1", "db.one="} {
		if err := (routes{}).Set(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// A server name is compared case-insensitively and without a trailing root dot,
// on both the route flag and the SNI.
func TestServerNameNormalization(t *testing.T) {
	up := startUpstream(t)
	routing := routes{}
	if err := routing.Set("DB.One.Sibilla.LocalHost.= " + up.addr); err != nil {
		t.Fatal(err)
	}
	if _, ok := routing["db.one.sibilla.localhost"]; !ok {
		t.Fatalf("the -route name was not normalized: %v", routing)
	}
	addr, logBuf := startRouter(t, routing)

	for _, sni := range []string{"db.one.sibilla.localhost.", "DB.ONE.SIBILLA.LOCALHOST"} {
		c := dialSSL(t, addr)
		hello := clientHello(sni)
		if _, err := c.Write(hello); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(hello))
		if _, err := io.ReadFull(c, got); err != nil {
			t.Fatalf("%s: not routed to the upstream: %v", sni, err)
		}
		select {
		case <-up.hellos:
		default:
			t.Fatalf("%s: the upstream saw nothing", sni)
		}
	}
	waitForLog(t, logBuf, "upstream "+up.addr)
}

// A client that sends an SSLRequest and then goes quiet must not hold the
// connection and a goroutine forever.
func TestStalledClientAfterSslRequestCloses(t *testing.T) {
	old := prePipeTimeout
	prePipeTimeout = 200 * time.Millisecond
	t.Cleanup(func() { prePipeTimeout = old })

	up := startUpstream(t)
	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": up.addr})

	c := dialSSL(t, addr) // answers S, then the test says nothing more
	start := time.Now()
	expectClosed(t, c)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("the router took %s to give up on a stalled client", elapsed)
	}
	waitForLog(t, logBuf, "ClientHello read failed")
}

// Same for a client that connects and never sends a first message at all.
func TestClientSendingNothingCloses(t *testing.T) {
	old := prePipeTimeout
	prePipeTimeout = 200 * time.Millisecond
	t.Cleanup(func() { prePipeTimeout = old })

	up := startUpstream(t)
	addr, logBuf := startRouter(t, routes{"db.one.sibilla.localhost": up.addr})

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	expectClosed(t, c)
	waitForLog(t, logBuf, "no first message")
}
