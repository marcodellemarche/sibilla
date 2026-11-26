package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"sibilla/internal/store"
)

// adminMoving prints one ref per line for every project a Helm run is touching:
// one coming up, going away, or behind on something the platform sets. The
// upgrade waits for this to print nothing before it replaces the platform.
func adminMoving() {
	url := os.Getenv("SIBILLA_DATABASE_URL")
	if url == "" {
		fmt.Fprintln(os.Stderr, "SIBILLA_DATABASE_URL is not set")
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	s, err := store.Open(ctx, url)
	if err != nil {
		fmt.Fprintf(os.Stderr, "open the platform database: %v\n", err)
		os.Exit(1)
	}
	defer s.Close()

	moving, err := s.ProjectsMoving(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
	for _, ref := range moving {
		fmt.Println(ref)
	}
}
