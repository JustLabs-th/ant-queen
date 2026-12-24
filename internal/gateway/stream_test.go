package gateway

import (
	"errors"
	"io"
	"strings"
	"testing"

	"ant-queen/internal/store"
)

func passthroughFrame(b []byte) ([]byte, error) { return b, nil }

func TestStreamBatchesCommitBeforeSend(t *testing.T) {
	const frame = "data: x\n\n"
	const frames = 2*maxBatchFrames + 8
	committed, written, calls := 0, 0, 0
	err := captureStream(strings.NewReader(strings.Repeat(frame, frames)), passthroughFrame, func(events []store.CaptureEvent, n int) error {
		calls++
		if n > maxBatchFrames || len(events) != 2*n || (calls == 1 && n != maxBatchFrames) {
			t.Fatal(n, len(events))
		}
		for i := 0; i < len(events); i += 2 {
			if events[i].Stage != "upstream_response_event" || events[i+1].Stage != "client_response_event" {
				t.Fatal(events)
			}
		}
		committed += n
		return nil
	}, func(b []byte) error {
		written++
		if written > committed || string(b) != frame {
			t.Fatal(written, committed)
		}
		return nil
	})
	if err != nil || written != frames || calls != 3 {
		t.Fatal(err, written, calls)
	}
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(b []byte) (int, error) { return f(b) }

func TestStreamFlushBeforeNextRead(t *testing.T) {
	reads, writes := 0, 0
	src := readFunc(func(b []byte) (int, error) {
		reads++
		if reads == 1 {
			return copy(b, "data: a\n\ndata: b\n\ndata: par"), nil
		}
		if writes != 2 {
			t.Fatalf("stream stalled behind a partial frame: %d writes", writes)
		}
		return copy(b, "tial\n\n"), io.EOF
	})
	err := captureStream(src, passthroughFrame, func([]store.CaptureEvent, int) error { return nil }, func([]byte) error { writes++; return nil })
	if err != nil || writes != 3 {
		t.Fatal(err, writes)
	}
}

func TestStreamFailuresNeverReplay(t *testing.T) {
	for _, fail := range []string{"commit", "write", "convert"} {
		t.Run(fail, func(t *testing.T) {
			calls, writes := 0, 0
			fault := errors.New("fault")
			err := captureStream(io.MultiReader(strings.NewReader("data: a\n\n"), strings.NewReader("data: b\n\ndata: c\n\n")), func(b []byte) ([]byte, error) {
				if fail == "convert" && strings.Contains(string(b), ": c") {
					return nil, fault
				}
				return b, nil
			}, func(events []store.CaptureEvent, n int) error {
				calls++
				if calls == 2 && fail == "commit" {
					return fault
				}
				if calls == 2 && fail == "convert" && (len(events) != 3 || events[2].Stage != "upstream_response_event") {
					t.Fatal(events)
				}
				return nil
			}, func(b []byte) error {
				writes++
				if fail == "write" && writes == 2 {
					return fault
				}
				return nil
			})
			want := 2
			if fail == "commit" {
				want = 1
			}
			if !errors.Is(err, fault) || calls != 2 || writes != want {
				t.Fatal(err, calls, writes)
			}
		})
	}
}

func TestStreamBatchByteLimit(t *testing.T) {
	frame := "data: " + strings.Repeat("x", maxBatchBytes/3) + "\n\n"
	commits := 0
	err := captureStream(strings.NewReader(strings.Repeat(frame, 4)), passthroughFrame, func(events []store.CaptureEvent, n int) error {
		commits++
		if n != 1 {
			t.Fatal("exceeded byte limit", n)
		}
		return nil
	}, func([]byte) error { return nil })
	if err != nil || commits != 4 {
		t.Fatal(err, commits)
	}
}
