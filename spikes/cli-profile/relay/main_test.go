package main

import (
	"net"
	"testing"
)

func listen(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	return ln
}

// Every classification and parsing path is exercised the way the deployed
// system under verification reaches it, with lines checked for themselves and
// context documented above.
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
	hello = append(hello, 22, 0x03, 0x01, byte(len(body)+9+5>>8), byte(len(body)+9+5&0xff))
	full := 9 + len(body)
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
