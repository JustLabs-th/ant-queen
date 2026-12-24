package store

import (
	"sync/atomic"
	"testing"
)

func TestCoalescerCoversRequestsMadeDuringARunWithOneMore(t *testing.T) {
	var c coalescer
	var runs atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	job := func() {
		if runs.Add(1) == 1 {
			close(started)
			<-release
		}
	}
	c.run("key", job)
	<-started
	for range 10 {
		c.run("key", job)
	}
	other := make(chan struct{})
	c.run("other", func() { close(other) })
	<-other // another key does not wait for this one
	close(release)
	c.active.Wait()
	if n := runs.Load(); n != 2 {
		t.Fatalf("runs=%d, want the first and one more", n)
	}
	c.run("key", job)
	c.active.Wait()
	if n := runs.Load(); n != 3 {
		t.Fatalf("runs=%d, a later request must run again", n)
	}
}
