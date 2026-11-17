// Command relay forwards TCP connections to a PostgreSQL server byte for
// byte. With -route flags it picks the upstream from the TLS server name
// instead, and TLS stays end to end between client and upstream.
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	sslRequestCode    = 80877103
	gssapiRequestCode = 80877104
	protocolVersion3  = 196608
	// record header (5) + handshake header (4) is the smallest prefix that
	// reveals the full ClientHello length.
	handshakeHeaderLen = 9
)

// classify names the client's first message the way the PostgreSQL protocol
// spells it.
func classify(first []byte) (kind string) {
	if len(first) < 8 {
		return "short preamble: not a PostgreSQL client"
	}
	if first[0] == 22 && first[1] == 3 {
		return "TLS ClientHello without SSLRequest (direct TLS)"
	}
	code := binary.BigEndian.Uint32(first[4:8])
	switch {
	case code == sslRequestCode:
		return "SSLRequest"
	case code == gssapiRequestCode:
		return "GSSAPIRequest"
	case code >= protocolVersion3:
		return fmt.Sprintf("plain startup (protocol %d.%d)", code>>16, code&0xffff)
	default:
		return fmt.Sprintf("unknown (code %d)", code)
	}
}

// helloReader wraps a connection and buffers everything read, so nothing
// consumed is lost from the copy the relay forwards later.
type helloReader struct {
	conn net.Conn
	buf  []byte
}

func (r *helloReader) read(n int) ([]byte, error) {
	chunk := make([]byte, n)
	if _, err := io.ReadFull(r.conn, chunk); err != nil {
		return nil, err
	}
	r.buf = append(r.buf, chunk...)
	return chunk, nil
}

// readClientHello reads TLS records off the client until the whole first
// handshake message is buffered, and returns those bytes for forwarding.
func readClientHello(r *helloReader, maxLen int) ([]byte, error) {
	total := 0
	for total == 0 {
		if _, err := r.read(5); err != nil {
			return nil, err
		}
		// the buf tail is the record header just read: type, version, length
		head := r.buf[len(r.buf)-5:]
		recLen := int(binary.BigEndian.Uint16(head[3:5]))
		if recLen == 0 {
			return nil, fmt.Errorf("empty TLS record")
		}
		if _, err := r.read(recLen); err != nil {
			return nil, err
		}
		if len(r.buf) >= handshakeHeaderLen+4 && r.buf[5] == 1 {
			body := int(r.buf[6])<<16 | int(r.buf[7])<<8 | int(r.buf[8])
			total = handshakeHeaderLen + body
			if total > maxLen {
				return nil, fmt.Errorf("ClientHello of %d bytes exceeds max %d", total, maxLen)
			}
		}
	}
	for len(r.buf) < total {
		if _, err := r.read(5); err != nil {
			return nil, err
		}
		recLen := int(binary.BigEndian.Uint16(r.buf[len(r.buf)-2:]))
		if recLen == 0 {
			return nil, fmt.Errorf("empty TLS record")
		}
		if _, err := r.read(recLen); err != nil {
			return nil, err
		}
	}
	return r.buf[:total:total], nil
}

// sniFromClientHello extracts the server_name from a TLS ClientHello, or ""
// when it carries none. Pure parsing: it never touches the connection.
func sniFromClientHello(hello []byte) string {
	if len(hello) < handshakeHeaderLen {
		return ""
	}
	// Start after the handshake header, inside the ClientHello body.
	p := handshakeHeaderLen
	if p+34 > len(hello) { // client version (2) + random (32)
		return ""
	}
	p += 34
	if p >= len(hello) {
		return ""
	}
	sidLen := int(hello[p])
	p++
	if p+sidLen > len(hello) {
		return ""
	}
	p += sidLen
	if p+2 > len(hello) {
		return ""
	}
	csLen := int(binary.BigEndian.Uint16(hello[p : p+2]))
	p += 2
	if p+csLen > len(hello) {
		return ""
	}
	p += csLen
	if p >= len(hello) {
		return ""
	}
	coLen := int(hello[p])
	p++
	if p+coLen > len(hello) {
		return ""
	}
	p += coLen
	if p+2 > len(hello) {
		return ""
	}
	extsLen := int(binary.BigEndian.Uint16(hello[p : p+2]))
	p += 2
	end := len(hello)
	if extsEnd := p + extsLen; extsEnd < end {
		end = extsEnd
	}
	for p+4 <= end {
		extType := binary.BigEndian.Uint16(hello[p : p+2])
		extLen := int(binary.BigEndian.Uint16(hello[p+2 : p+4]))
		p += 4
		if p+extLen > end {
			return ""
		}
		if extType == 0 {
			return sniFromServerNameExt(hello[p : p+extLen])
		}
		p += extLen
	}
	return ""
}

func sniFromServerNameExt(ext []byte) string {
	if len(ext) < 5 || ext[2] != 0 { // host_name is the one list entry PostgreSQL clients send
		return ""
	}
	nameLen := int(binary.BigEndian.Uint16(ext[3:5]))
	if 3+nameLen > len(ext) {
		return ""
	}
	return string(ext[5 : 5+nameLen])
}

// connSeq is only ever touched by the accept loop, which hands each
// connection its number.
var connSeq int

func nextSeq() int {
	connSeq++
	return connSeq
}

func handle(client net.Conn, seq int, upstream string, out *log.Logger) {
	defer client.Close()
	remote := remoteIP(client)

	first := make([]byte, 8)
	if _, err := io.ReadFull(client, first); err != nil {
		return
	}
	kind := classify(first)

	server, err := net.Dial("tcp", upstream)
	if err != nil {
		out.Printf("conn %d from %s: connect to %s failed: %v", seq, remote, upstream, err)
		return
	}
	defer server.Close()
	if _, err := server.Write(first); err != nil {
		return
	}

	if kind == "SSLRequest" {
		var reply [1]byte
		if _, err := io.ReadFull(server, reply[:]); err != nil {
			return
		}
		// The client only sends its ClientHello after seeing the S, so reply
		// first or the two sides deadlock.
		if _, err := client.Write(reply[:]); err != nil {
			return
		}
		if reply[0] == 'S' {
			// Read just enough of the ClientHello to find the SNI, forward it
			// untouched, then go blind.
			hr := &helloReader{conn: client}
			hello, err := readClientHello(hr, 1<<17)
			if err != nil {
				out.Printf("conn %d from %s: first message: SSLRequest, hello read failed: %v", seq, remote, err)
				return
			}
			sni := sniFromClientHello(hello)
			if sni == "" {
				out.Printf("conn %d from %s: first message: SSLRequest, ClientHello: no SNI", seq, remote)
			} else {
				out.Printf("conn %d from %s: first message: SSLRequest, ClientHello SNI: %s", seq, remote, sni)
			}
			if _, err := server.Write(hello); err != nil {
				return
			}
			pipe(client, server)
			return
		}
		out.Printf("conn %d from %s: first message: SSLRequest, server refused TLS", seq, remote)
	} else {
		out.Printf("conn %d from %s: first message: %s", seq, remote, kind)
	}
	pipe(client, server)
}

// drainStartup consumes the remainder of a startup message whose first 8
// bytes are already read, so the later close is a clean FIN.
func drainStartup(client net.Conn, first []byte) {
	total := int(binary.BigEndian.Uint32(first[0:4]))
	if total <= 8 || total > 1<<16 {
		return
	}
	_, _ = io.ReadFull(client, make([]byte, total-8))
}

// errorResponse builds a PostgreSQL ErrorResponse with the given message, so
// a client that skipped TLS fails at once instead of waiting for a reply that
// never comes.
func errorResponse(message string) []byte {
	var fields []byte
	for _, f := range []struct {
		code  byte
		value string
	}{
		{'S', "FATAL"},
		{'V', "FATAL"},
		{'C', "28000"},
		{'M', message},
	} {
		fields = append(fields, f.code)
		fields = append(fields, f.value...)
		fields = append(fields, 0)
	}
	fields = append(fields, 0)
	msg := make([]byte, 5+len(fields))
	msg[0] = 'E'
	// The length covers itself and the body, not the message type byte.
	binary.BigEndian.PutUint32(msg[1:5], uint32(len(msg)-1))
	copy(msg[5:], fields)
	return msg
}

// tlsRequired is the one message both refusal paths use: a plaintext client
// and a client that named no known project end up reading it.
const tlsRequired = "this port needs TLS and the server name of a known project"

// prePipeTimeout bounds everything the router reads and writes before it goes
// blind, so a stalled client or upstream cannot hold a goroutine and a socket.
var prePipeTimeout = 10 * time.Second

// normalizeHostName makes a server name comparable: DNS names are case
// insensitive and may carry a trailing root dot.
func normalizeHostName(name string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(name)), ".")
}

// router answers the SSLRequest itself, reads the server name, and forwards
// the connection to the upstream registered for that name. It never
// terminates TLS: the ClientHello travels to the upstream untouched.
type router struct {
	routes map[string]string
	out    *log.Logger
}

func remoteIP(conn net.Conn) string {
	if addr, ok := conn.RemoteAddr().(*net.TCPAddr); ok {
		return addr.IP.String()
	}
	return "unknown"
}

func (rt *router) handle(client net.Conn, seq int) {
	defer client.Close()
	remote := remoteIP(client)

	deadline := time.Now().Add(prePipeTimeout)
	if err := client.SetDeadline(deadline); err != nil {
		return
	}

	first := make([]byte, 8)
	if _, err := io.ReadFull(client, first); err != nil {
		rt.out.Printf("conn %d from %s: no first message: %v, closing", seq, remote, err)
		return
	}
	kind := classify(first)
	if kind != "SSLRequest" {
		// Direct TLS is a real ClientHello as the first bytes: there is no
		// SSLRequest to answer, so log it and close.
		if strings.HasPrefix(kind, "TLS ClientHello") {
			rt.out.Printf("conn %d from %s: first message: %s, closing", seq, remote, kind)
			return
		}
		// Read the rest of the startup message before answering: closing with
		// unread bytes turns the close into a reset, which can discard the
		// ErrorResponse before the client reads it.
		drainStartup(client, first)
		rt.out.Printf("conn %d from %s: first message: %s, closing: %s", seq, remote, kind, tlsRequired)
		if _, err := client.Write(errorResponse(tlsRequired)); err != nil {
			return
		}
		return
	}

	if _, err := client.Write([]byte{'S'}); err != nil {
		return
	}
	hr := &helloReader{conn: client}
	hello, err := readClientHello(hr, 1<<17)
	if err != nil {
		rt.out.Printf("conn %d from %s: first message: SSLRequest, ClientHello read failed: %v, closing", seq, remote, err)
		return
	}
	sni := sniFromClientHello(hello)
	if sni == "" {
		rt.out.Printf("conn %d from %s: first message: SSLRequest, ClientHello: no SNI, closing", seq, remote)
		return
	}
	upstream, ok := rt.routes[normalizeHostName(sni)]
	if !ok {
		rt.out.Printf("conn %d from %s: first message: SSLRequest, ClientHello SNI: %s, no route for this server name, closing", seq, remote, sni)
		return
	}

	server, err := net.Dial("tcp", upstream)
	if err != nil {
		rt.out.Printf("conn %d from %s: ClientHello SNI: %s, upstream %s, connect failed: %v, closing", seq, remote, sni, upstream, err)
		return
	}
	defer server.Close()
	if err := server.SetDeadline(deadline); err != nil {
		return
	}

	sslRequest := make([]byte, 8)
	binary.BigEndian.PutUint32(sslRequest, 8)
	binary.BigEndian.PutUint32(sslRequest[4:], sslRequestCode)
	if _, err := server.Write(sslRequest); err != nil {
		rt.out.Printf("conn %d from %s: ClientHello SNI: %s, upstream %s, SSLRequest write failed: %v, closing", seq, remote, sni, upstream, err)
		return
	}
	var reply [1]byte
	if _, err := io.ReadFull(server, reply[:]); err != nil {
		rt.out.Printf("conn %d from %s: ClientHello SNI: %s, upstream %s, SSLRequest reply failed: %v, closing", seq, remote, sni, upstream, err)
		return
	}
	if reply[0] != 'S' {
		rt.out.Printf("conn %d from %s: ClientHello SNI: %s, upstream %s refused TLS, closing", seq, remote, sni, upstream)
		return
	}
	if _, err := server.Write(hello); err != nil {
		rt.out.Printf("conn %d from %s: ClientHello SNI: %s, upstream %s, hello write failed: %v, closing", seq, remote, sni, upstream, err)
		return
	}

	rt.out.Printf("conn %d from %s: first message: SSLRequest, ClientHello SNI: %s, upstream %s", seq, remote, sni, upstream)
	// The bytes now flow without a deadline: a long query is not a stall.
	_ = client.SetDeadline(time.Time{})
	_ = server.SetDeadline(time.Time{})
	pipe(client, server)
}

// routes collects repeated -route <server name>=<host:port> flags.
type routes map[string]string

func (r routes) String() string {
	parts := make([]string, 0, len(r))
	for name, upstream := range r {
		parts = append(parts, name+"="+upstream)
	}
	return strings.Join(parts, ",")
}

func (r routes) Set(value string) error {
	name, upstream, ok := strings.Cut(value, "=")
	if !ok || name == "" || upstream == "" {
		return fmt.Errorf("want <server name>=<host:port>, got %q", value)
	}
	name = normalizeHostName(name)
	upstream = strings.TrimSpace(upstream)
	if name == "" || upstream == "" {
		return fmt.Errorf("want <server name>=<host:port>, got %q", value)
	}
	if _, exists := r[name]; exists {
		return fmt.Errorf("duplicate route for %q", name)
	}
	r[name] = upstream
	return nil
}

// pipe copies both directions until either side closes or errors.
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { _, _ = io.Copy(b, a); wg.Done() }()
	go func() { _, _ = io.Copy(a, b); wg.Done() }()
	wg.Wait()
}

// genCertDir writes a throwaway self-signed certificate and key into dir.
// Extra names become DNS subject alternative names, which is what TLS clients
// actually check; a wildcard entry is copied verbatim.
func genCertDir(dir string, cn string, sans []string) error {
	if cn == "" {
		return fmt.Errorf("-gen-cert needs -cn")
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: cn},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     sans,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	cert, err := os.Create(dir + "/cert.pem")
	if err != nil {
		return err
	}
	defer cert.Close()
	if err := pem.Encode(cert, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
		return err
	}
	keyFile, err := os.OpenFile(dir+"/key.pem", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer keyFile.Close()
	return pem.Encode(keyFile, &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
}

func main() {
	addr := flag.String("addr", "127.0.0.1:5432", "listen address")
	upstream := flag.String("upstream", "127.0.0.1:15432", "address to forward to")
	routing := routes{}
	flag.Var(routing, "route", "route <server name>=<host:port> by TLS server name; repeatable, switches to routing mode")
	genCert := flag.String("gen-cert", "", "write a self-signed <dir>/cert.pem and key.pem for CN, then exit")
	cn := flag.String("cn", "", "common name for -gen-cert")
	sans := multiFlag{}
	flag.Var(&sans, "san", "DNS name to add as a subject alternative name for -gen-cert; repeatable, wildcards allowed")
	flag.Parse()

	if *genCert != "" {
		if err := genCertDir(*genCert, *cn, sans); err != nil {
			fmt.Fprintf(os.Stderr, "relay: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "relay: %v\n", err)
		os.Exit(1)
	}
	out := log.New(os.Stdout, "", 0) // request log on stdout
	if len(routing) > 0 {
		rt := &router{routes: routing, out: out}
		fmt.Fprintf(os.Stderr, "relay listening on %s, routing by server name: %s\n", ln.Addr(), routing.String())
		for {
			conn, err := ln.Accept()
			if err != nil {
				fmt.Fprintf(os.Stderr, "relay: accept: %v\n", err)
				os.Exit(1)
			}
			go rt.handle(conn, nextSeq())
		}
	}
	fmt.Fprintf(os.Stderr, "relay listening on %s, forwarding to %s\n", ln.Addr(), *upstream)
	for {
		conn, err := ln.Accept()
		if err != nil {
			fmt.Fprintf(os.Stderr, "relay: accept: %v\n", err)
			os.Exit(1)
		}
		go handle(conn, nextSeq(), *upstream, out)
	}
}
