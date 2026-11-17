// Command relay forwards TCP connections to a PostgreSQL server byte for
// byte, logging how each client opens (SSLRequest, GSSAPI request or plain
// startup) and the TLS server name when a ClientHello follows.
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
	remote := "unknown"
	if addr, ok := client.RemoteAddr().(*net.TCPAddr); ok {
		remote = addr.IP.String()
	}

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

// pipe copies both directions until either side closes or errors.
func pipe(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { _, _ = io.Copy(b, a); wg.Done() }()
	go func() { _, _ = io.Copy(a, b); wg.Done() }()
	wg.Wait()
}

// genCertDir writes a throwaway self-signed certificate and key into dir, so
// verify-db.sh can enable TLS in Postgres without any host tool but Go.
func genCertDir(dir, cn string) error {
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
	genCert := flag.String("gen-cert", "", "write a self-signed <dir>/cert.pem and key.pem for CN, then exit")
	cn := flag.String("cn", "", "common name for -gen-cert")
	flag.Parse()

	if *genCert != "" {
		if err := genCertDir(*genCert, *cn); err != nil {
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
