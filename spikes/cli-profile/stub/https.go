package main

import (
	"crypto/tls"
	"fmt"
	"net"
)

// listenTLS binds and wraps the listener with its certificate, so the main
// function can treat TLS and plain listeners the same way.
func listenTLS(addr, certFile, keyFile string) (net.Listener, error) {
	if keyFile == "" {
		return nil, fmt.Errorf("-tenant with TLS needs -key too")
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	return tls.NewListener(ln, &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
	}), nil
}
