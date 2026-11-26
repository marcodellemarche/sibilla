package main

import (
	"flag"
	"fmt"
	"os"
	"time"
)

// adminPause waits, and does nothing else. The images are distroless, so there
// is no shell and no sleep to put in a pod's preStop hook: this is the pause
// that lets the ingress drop a pod before the pod goes.
func adminPause(args []string) {
	flags := flag.NewFlagSet("sibilla-api pause", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	wait := flags.Duration("for", 5*time.Second, "how long to wait")
	if err := flags.Parse(args); err != nil {
		os.Exit(2)
	}
	if *wait <= 0 {
		fmt.Fprintln(os.Stderr, "pause: --for must be more than nothing")
		os.Exit(2)
	}
	time.Sleep(*wait)
}
