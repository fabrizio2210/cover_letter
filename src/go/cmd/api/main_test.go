package main

import (
	"net/http"
	"testing"
	"time"
)

func TestNewHTTPServerSetsGuardrailTimeouts(t *testing.T) {
	handler := http.NewServeMux()
	server := newHTTPServer(":8080", handler)
	if server.Addr != ":8080" || server.Handler != handler {
		t.Fatalf("unexpected server basics: addr=%q handler=%v", server.Addr, server.Handler)
	}
	if server.ReadHeaderTimeout != 5*time.Second || server.ReadTimeout != 15*time.Second || server.WriteTimeout != 30*time.Second || server.IdleTimeout != 60*time.Second {
		t.Fatalf("unexpected timeouts: %+v", server)
	}
	if server.MaxHeaderBytes != 64*1024 {
		t.Fatalf("unexpected MaxHeaderBytes: %d", server.MaxHeaderBytes)
	}
}
