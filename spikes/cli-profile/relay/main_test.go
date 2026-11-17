package main

import (
	"bytes"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"io"
	"log"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
)

// listen starts a throwaway loopback listener for a test.
func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// The first-message classifier: one case per kind it can return.
func TestClassifyAndSni(t *testing.T) {
	msg := func(len int, code uint32) []byte {
		b := make([]byte, 8)
		put32(b, uint32(len))
		put32(b[4:], code)
		return b
	}
	if got := classify(msg(8, 80877103)); got != "SSLRequest" {
		t.Errorf("SSLRequest: got %q", got)
	}
	if got := classify(msg(8, 80877104)); got != "GSSAPIRequest" {
		t.Errorf("GSSAPIRequest: got %q", got)
	}
	if got := classify(msg(57, 196608)); got != "plain startup (protocol 3.0)" {
		t.Errorf("startup: got %q", got)
	}
	if got := classify(msg(8, 1234)); got != "unknown (code 1234)" {
		t.Errorf("unknown: got %q", got)
	}
}

func put32(b []byte, v uint32) {
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
}

// clientHello builds a real, empty ClientHello inside one TLS record.
func clientHello(serverName string) []byte {
	ext := []byte{}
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

func TestNilSniIfNoServerName(t *testing.T) {
	if sni := sniFromClientHello(clientHello("")); sni != "" {
		t.Errorf("no server_name: got SNI %q, want empty", sni)
	}
	wanted := "db.foo.sibilla.localhost"
	hello := clientHello("db.foo.sibilla.localhost")
	if sni := sniFromClientHello(hello); sni != wanted {
		t.Errorf("got SNI %q, want %q", sni, wanted)
	}
	// truncations of a valid hello must never panic, only return empty
	for i := range hello {
		if sni := sniFromClientHello(hello[:i]); sni != "" && i < len(hello)-6 {
			t.Fatalf("truncated hello at %d parsed as %q", i, sni)
		}
	}
}

func TestNilSniMalformed(t *testing.T) {
	cases := [][]byte{nil, {22}, {22, 3, 3, 0, 5, 1, 255, 255, 255}}
	for i, c := range cases {
		if sni := sniFromClientHello(c); sni != "" {
			t.Errorf("case %d: got SNI %q, want empty", i, sni)
		}
	}
}

// The S answer, end to end over real sockets: the reply reaches the client
// first, the ClientHello passes through unchanged, and the SNI is logged.
func TestRelayTlsPath(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()

	helloSeen := make(chan []byte, 1)
	go func() {
		c, err := upstream.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		first := make([]byte, 8)
		if _, err := io.ReadFull(c, first); err != nil {
			return
		}
		// answer "SSL supported"
		if _, err := c.Write([]byte{'S'}); err != nil {
			return
		}
		// read record header then the rest of the handshake, and echo
		// everything back so the client sees its payload survive the
		// relay; io.ReadAll would block until the client hangs up.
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
		helloSeen <- hello
		if _, err := c.Write(hello); err != nil {
			return
		}
	}()

	logBuf := &bytes.Buffer{}
	logger := log.New(logBuf, "", 0)

	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relayLn.Close()
	go func() {
		for {
			c, err := relayLn.Accept()
			if err != nil {
				return
			}
			go handle(c, nextSeq(), upstream.Addr().String(), logger)
		}
	}()

	client, err := net.Dial("tcp", relayLn.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	sslRequest := make([]byte, 8)
	put32(sslRequest, 8)
	put32(sslRequest[4:], sslRequestCode)
	if _, err := client.Write(sslRequest); err != nil {
		t.Fatal(err)
	}
	var reply [1]byte
	if _, err := io.ReadFull(client, reply[:]); err != nil {
		t.Fatal(err)
	}
	if reply[0] != 'S' {
		t.Fatalf("client got %q, want S through the relay", reply[0])
	}

	hello := clientHello("db.test.sibilla.localhost")
	if _, err := client.Write(hello); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(hello))
	if _, err := io.ReadFull(client, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, hello) {
		t.Fatalf("payload changed through the relay: % x", got)
	}
	select {
	case seen := <-helloSeen:
		if !bytes.Equal(seen, hello) {
			t.Fatalf("upstream got different bytes: % x", seen)
		}
	default:
		t.Fatal("upstream never received the ClientHello")
	}
	if s := logBuf.String(); !strings.Contains(s, "ClientHello SNI: db.test.sibilla.localhost") {
		t.Fatalf("relay log %q has no SNI line", s)
	}
}

func TestGenCertDirAddsSANs(t *testing.T) {
	dir := t.TempDir()
	cn := "db.ref.sibilla.localhost"
	if err := genCertDir(dir, cn, []string{"*.sibilla.localhost", "sibilla.localhost"}); err != nil {
		t.Fatalf("genCertDir: %v", err)
	}
	pemData, err := os.ReadFile(dir + "/cert.pem")
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pemData)
	if block == nil {
		t.Fatal("no PEM block in cert.pem")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"*.sibilla.localhost", "sibilla.localhost"}
	if !reflect.DeepEqual(cert.DNSNames, want) {
		t.Errorf("DNSNames = %v, want %v", cert.DNSNames, want)
	}
	if cert.Subject.CommonName != cn {
		t.Errorf("CommonName = %q, want %q", cert.Subject.CommonName, cn)
	}
}
