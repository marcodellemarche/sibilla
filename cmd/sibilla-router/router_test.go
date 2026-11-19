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

	"sibilla/internal/engine"
)

const testDomain = "sibilla.localhost"

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

func put32(b []byte, v uint32) {
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
}

// clientHello builds a real, empty ClientHello inside one TLS record.
func clientHello(serverName string) []byte {
	var ext []byte
	if serverName != "" {
		name := []byte(serverName)
		list := make([]byte, 0, 5+len(name))
		// list entry: name type, length, value; the list itself is prefixed by its length
		list = append(list, 0)
		list = append(list, byte(len(name)>>8), byte(len(name)))
		list = append(list, name...)
		data := append([]byte{byte(len(list) >> 8), byte(len(list))}, list...)
		// extension entry: 2-byte type (0 = server_name), 2-byte length, then the data
		ext = append([]byte{0x00, 0x00, byte(len(data) >> 8), byte(len(data))}, data...)
	}

	body := []byte{0x03, 0x03}
	for range 32 {
		body = append(body, 7)
	}
	body = append(body, 0)                    // session id
	body = append(body, 0x00, 0x02, 0x13, 01) // one cipher suite
	body = append(body, 0x01, 00)             // one compression method
	exts := make([]byte, 2+len(ext))
	exts[0] = byte(len(ext) >> 8)
	exts[1] = byte(len(ext))
	copy(exts[2:], ext)
	body = append(body, exts...)

	hello := make([]byte, 0, 9+len(body)+5)
	recLen := 4 + len(body) // handshake header plus body fit in one record
	hello = append(hello, 22, 0x03, 0x01, byte(recLen>>8), byte(recLen))
	// handshake header: type 1, 3-byte length of the ClientHello body
	full := len(body)
	hello = append(hello, 1, byte(full>>16), byte(full>>8), byte(full))
	hello = append(hello, body...)

	return hello
}

func TestClassify(t *testing.T) {
	msg := func(length int, code uint32) []byte {
		b := make([]byte, 8)
		put32(b, uint32(length))
		put32(b[4:], code)
		return b
	}
	checks := []struct {
		got  string
		want string
	}{
		{classify(msg(8, 80877103)), "SSLRequest"},
		{classify(msg(8, 80877104)), "GSSAPIRequest"},
		{classify(msg(57, 196608)), "plain startup (protocol 3.0)"},
		{classify(msg(8, 1234)), "unknown (code 1234)"},
		{classify([]byte{22, 3, 1, 0, 4}), "short preamble: not a PostgreSQL client"},
		{classify([]byte{22, 3, 1, 0, 4, 1, 0, 0}), "TLS ClientHello without SSLRequest (direct TLS)"},
	}
	for _, check := range checks {
		if check.got != check.want {
			t.Errorf("classify = %q, want %q", check.got, check.want)
		}
	}
}

func TestSniFromClientHello(t *testing.T) {
	want := "db.abcdefghijklmnopqrst.sibilla.localhost"
	hello := clientHello(want)
	if got := sniFromClientHello(hello); got != want {
		t.Errorf("got SNI %q, want %q", got, want)
	}
	if got := sniFromClientHello(clientHello("")); got != "" {
		t.Errorf("no server_name: got SNI %q, want empty", got)
	}
	// A truncated hello must return empty, never panic.
	for i := range hello {
		if sni := sniFromClientHello(hello[:i]); sni != "" && i < len(hello)-6 {
			t.Fatalf("truncated hello at %d parsed as %q", i, sni)
		}
	}
	for _, malformed := range [][]byte{nil, {22}, {22, 3, 3, 0, 5, 1, 255, 255, 255}} {
		if got := sniFromClientHello(malformed); got != "" {
			t.Errorf("malformed % x: got SNI %q, want empty", malformed, got)
		}
	}
}

// The route comes from the name alone.
func TestUpstreamFor(t *testing.T) {
	const ref = "abcdefghijklmnopqrst"
	checks := []struct {
		name   string
		domain string
		want   string
		reason string
	}{
		{"db." + ref + ".sibilla.localhost", testDomain, ref + "-supabase-project-postgres." + ref + ".svc.cluster.local:5432", ""},
		{"DB." + ref + ".Sibilla.LocalHost.", testDomain, ref + "-supabase-project-postgres." + ref + ".svc.cluster.local:5432", "case and the root dot do not matter"},
		{"db." + ref + ".example.test", "example.test", ref + "-supabase-project-postgres." + ref + ".svc.cluster.local:5432", "the domain is configuration"},
		{"db." + ref + ".other.test", testDomain, "", "another domain"},
		{ref + ".sibilla.localhost", testDomain, "", "no db prefix"},
		{"db.sibilla.localhost", testDomain, "", "no ref"},
		{"db.abcdefghijklmnopqrs.sibilla.localhost", testDomain, "", "19 letters"},
		{"db.abcdefghijklmnopqrstu.sibilla.localhost", testDomain, "", "21 letters"},
		{"db.ABCDEFGHIJKLMNOPQRST.sibilla.localhost", testDomain, ref + "-supabase-project-postgres." + ref + ".svc.cluster.local:5432", "a DNS name is case insensitive"},
		{"db.abcdefghijklmnopqrs1.sibilla.localhost", testDomain, "", "a digit"},
		{"db.abcdefghijklmnopqrs-.sibilla.localhost", testDomain, "", "a hyphen"},
		{"db..sibilla.localhost", testDomain, "", "an empty ref"},
		{"", testDomain, "", "no name"},
		{"sibilla.localhost", testDomain, "", "the bare domain"},
	}
	for _, check := range checks {
		got, err := upstreamFor(check.name, check.domain)
		switch {
		case check.want == "" && err == nil:
			t.Errorf("%q (%s): routed to %q, want a refusal", check.name, check.reason, got)
		case check.want != "" && err != nil:
			t.Errorf("%q (%s): refused: %v", check.name, check.reason, err)
		case check.want != "" && got != check.want:
			t.Errorf("%q (%s): routed to %q, want %q", check.name, check.reason, got, check.want)
		}
	}
}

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

// startRouter runs the router on a loopback listener, with the server names
// the test cares about pointed at its fake upstreams.
func startRouter(t *testing.T, routing map[string]string) (string, *syncBuffer) {
	t.Helper()
	ln := listen(t)
	buf := &syncBuffer{}
	rt := &router{
		domain: testDomain,
		out:    log.New(buf, "", 0),
		resolve: func(serverName string) (string, error) {
			if upstream, ok := routing[normalizeHostName(serverName)]; ok {
				return upstream, nil
			}
			return upstreamFor(serverName, testDomain)
		},
	}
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

// dialSSL sends an SSLRequest, expects S and returns the connection ready for a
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
	for range 200 {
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

// A routed connection end to end: the name picks the project, and the hello
// reaches that project's Postgres unchanged.
func TestRoutesTwoNamesToTwoUpstreams(t *testing.T) {
	first := startUpstream(t)
	second := startUpstream(t)
	const one = "db.abcdefghijklmnopqrst.sibilla.localhost"
	const two = "db.zyxwvutsrqponmlkjihg.sibilla.localhost"
	addr, logBuf := startRouter(t, map[string]string{one: first.addr, two: second.addr})

	for _, tc := range []struct {
		sni      string
		upstream *fakeUpstream
	}{
		{one, first},
		{two, second},
		{two, second},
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

	logged := logBuf.String()
	for _, want := range []string{
		"ClientHello SNI: " + one + ", upstream " + first.addr,
		"ClientHello SNI: " + two + ", upstream " + second.addr,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("log %q has no %q", logged, want)
		}
	}
}

func TestUnknownServerNameCloses(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

	c := dialSSL(t, addr)
	if _, err := c.Write(clientHello("db.notaref.sibilla.localhost")); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "SNI: db.notaref.sibilla.localhost, no route for this server name")
	select {
	case <-up.hellos:
		t.Fatal("an unknown server name reached an upstream")
	default:
	}
}

func TestMissingServerNameCloses(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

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
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))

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
	select {
	case <-up.hellos:
		t.Fatal("a plaintext connection reached an upstream")
	default:
	}
}

// Direct TLS has no SSLRequest to answer, so it is logged and closed.
func TestDirectTlsIsLoggedAndClosed(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Write(clientHello("db.abcdefghijklmnopqrst.sibilla.localhost")); err != nil {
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

	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": ln.Addr().String()})
	c := dialSSL(t, addr)
	if _, err := c.Write(clientHello("db.abcdefghijklmnopqrst.sibilla.localhost")); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "upstream "+ln.Addr().String()+" refused TLS, closing")
}

// A ClientHello bigger than the limit is refused before the router buffers an
// unbounded amount of it.
func TestOversizedClientHelloCloses(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

	c := dialSSL(t, addr)
	hello := clientHello("db.abcdefghijklmnopqrst.sibilla.localhost")
	// The handshake header claims 200 KiB: over the limit, so the router
	// refuses instead of waiting for a body that size.
	hello[6], hello[7], hello[8] = 3, 0x0d, 0x40
	if _, err := c.Write(hello); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "ClientHello of 200009 bytes exceeds max")
}

// A server name is compared case-insensitively and without a trailing root dot.
func TestServerNameNormalization(t *testing.T) {
	up := startUpstream(t)
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

	for _, sni := range []string{
		"db.abcdefghijklmnopqrst.sibilla.localhost.",
		"DB.ABCDEFGHIJKLMNOPQRST.SIBILLA.LOCALHOST",
	} {
		c := dialSSL(t, addr)
		if _, err := c.Write(clientHello(sni)); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(clientHello(sni)))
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
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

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
	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": up.addr})

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	expectClosed(t, c)
	waitForLog(t, logBuf, "no first message")
}

// An upstream that accepts and then says nothing must not hold the client.
func TestStalledUpstreamCloses(t *testing.T) {
	old := prePipeTimeout
	prePipeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { prePipeTimeout = old })

	ln := listen(t)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// read the SSLRequest and answer nothing at all
			go func() { defer c.Close(); _, _ = io.ReadFull(c, make([]byte, 8)) }()
		}
	}()

	addr, logBuf := startRouter(t, map[string]string{"db.abcdefghijklmnopqrst.sibilla.localhost": ln.Addr().String()})
	c := dialSSL(t, addr)
	if _, err := c.Write(clientHello("db.abcdefghijklmnopqrst.sibilla.localhost")); err != nil {
		t.Fatal(err)
	}
	expectClosed(t, c)
	waitForLog(t, logBuf, "SSLRequest reply failed")
}

// The router repeats the ref rule instead of importing the engine: keep the
// two equal.
func TestValidRefMatchesTheEngine(t *testing.T) {
	for _, ref := range []string{
		"abcdefghijklmnopqrst",
		"aaaaaaaaaaaaaaaaaaaa",
		"abcdefghijklmnopqrs",
		"abcdefghijklmnopqrstu",
		"abcdefghijklmnopqrsT",
		"abcdefghijklmnopqrs1",
		"abcdefghijklmnopqr-t",
		"",
	} {
		engineErr := engine.ValidateRef(ref)
		if got, want := validRef(ref), engineErr == nil; got != want {
			t.Errorf("validRef(%q) = %t, engine.ValidateRef says %v", ref, got, engineErr)
		}
	}
}
