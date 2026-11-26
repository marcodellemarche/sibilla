package main

// A stopping sites server keeps answering for a few seconds: the ingress takes
// that long to drop it, and a request that landed on it meanwhile would wait on
// a server that is gone.

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTheSitesServerAnswersWhileItIsStopping(t *testing.T) {
	server := &http.Server{
		Handler: newSitesHandler(newFakeSiteStore("", 0, nil), "example.test", log.New(io.Discard, "", 0)),
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.ListenAndServe()
	}()
	t.Cleanup(func() {
		_ = server.Close()
		<-done
	})

	// The same shutdown the process does on SIGTERM, with the pause in front.
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		<-ctx.Done()
		time.Sleep(sitesDrainDelay)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	asked := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	asked.Host = "any.example.test"
	recorder := httptest.NewRecorder()
	server.Handler.ServeHTTP(recorder, asked)
	if recorder.Code != http.StatusOK {
		t.Fatalf("the health check answered %d before the stop", recorder.Code)
	}

	// Told to stop, it answers for the whole pause and only then goes.
	stop()
	time.Sleep(sitesDrainDelay / 2)
	asked = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	asked.Host = "any.example.test"
	recorder = httptest.NewRecorder()
	server.Handler.ServeHTTP(recorder, asked)
	if recorder.Code != http.StatusOK {
		t.Errorf("the health check answered %d half way through the pause", recorder.Code)
	}
}
