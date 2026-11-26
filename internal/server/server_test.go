package server

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestRunHTTPStopsCleanlyWhenContextIsCancelled(t *testing.T) {
	logger := NewLogger(io.Discard, "test", 0)
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() { done <- RunHTTP(ctx, logger, "127.0.0.1:0", http.NotFoundHandler()) }()

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunHTTP() error = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunHTTP() did not return after context cancellation")
	}
}

func TestRunHTTPReturnsListenError(t *testing.T) {
	logger := NewLogger(io.Discard, "test", 0)
	err := RunHTTP(context.Background(), logger, "invalid-address", http.NotFoundHandler())
	if err == nil {
		t.Fatal("RunHTTP() error = nil, want a listen error")
	}
}
