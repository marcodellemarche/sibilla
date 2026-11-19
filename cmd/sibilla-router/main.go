// Command sibilla-router is the one front door on port 5432: it reads the TLS
// server name db.<ref>.<domain>, passes the TLS stream through to that
// project's Postgres, and refuses anything it cannot route.
package main

import (
	"fmt"
	"log"
	"net"
	"os"
	"strings"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	listenAddr := strings.TrimSpace(os.Getenv("SIBILLA_ROUTER_LISTEN_ADDR"))
	domain := strings.TrimSpace(os.Getenv("SIBILLA_ROUTER_DOMAIN"))
	if listenAddr == "" || domain == "" {
		fmt.Fprintln(os.Stderr, "sibilla-router: SIBILLA_ROUTER_LISTEN_ADDR and SIBILLA_ROUTER_DOMAIN come from the environment")
		os.Exit(2)
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sibilla-router: %v\n", err)
		os.Exit(1)
	}
	out := log.New(os.Stdout, "", 0) // the connection log on stdout
	rt := &router{domain: domain, out: out}
	fmt.Fprintf(os.Stderr, "sibilla-router listening on %s, routing db.<ref>.%s by server name\n", ln.Addr(), domain)

	for {
		conn, err := ln.Accept()
		if err != nil {
			fmt.Fprintf(os.Stderr, "sibilla-router: accept: %v\n", err)
			os.Exit(1)
		}
		go rt.handle(conn, nextSeq())
	}
}
