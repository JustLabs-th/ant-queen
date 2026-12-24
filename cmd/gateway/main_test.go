package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// A shutdown signal lets a request that is already streaming finish, rather than cancelling it.
func TestServeDrainsRunningRequests(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("first "))
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-release:
			w.Write([]byte("last"))
		case <-r.Context().Done():
		}
	})}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	stop, signal := context.WithCancel(context.Background())
	var draining atomic.Bool
	served := make(chan error, 1)
	go func() { served <- serve(stop, server, listener, &draining, 5*time.Second) }()

	body := make(chan string, 1)
	go func() {
		resp, e := http.Get("http://" + listener.Addr().String())
		if e != nil {
			body <- e.Error()
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		body <- string(b)
	}()
	<-started
	signal()
	// Draining has begun (readiness is off) while the stream is still open.
	for deadline := time.Now().Add(2 * time.Second); !draining.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("draining never began")
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	if got := <-body; got != "first last" {
		t.Fatalf("the running request was cut off: %q", got)
	}
	if e := <-served; e != nil {
		t.Fatalf("serve: %v", e)
	}
}

// Requests still running when the drain window ends are cut off, and serve says so.
func TestServeCutsOffAfterTheDrainWindow(t *testing.T) {
	finalized := make(chan struct{})
	started := make(chan struct{})
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		time.Sleep(25 * time.Millisecond)
		close(finalized)
	})}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	stop, signal := context.WithCancel(context.Background())
	var draining atomic.Bool
	served := make(chan error, 1)
	go func() { served <- serve(stop, server, listener, &draining, 100*time.Millisecond) }()
	go func() {
		if resp, e := http.Get("http://" + listener.Addr().String()); e == nil {
			resp.Body.Close()
		}
	}()
	<-started
	signal()
	if e := <-served; e == nil {
		t.Fatal("serve must report requests it cut off")
	}
	select {
	case <-finalized:
	default:
		t.Fatal("server returned before cleanup")
	}
}
