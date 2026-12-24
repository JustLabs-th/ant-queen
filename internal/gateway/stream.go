package gateway

import (
	"errors"
	"io"

	"ant-queen/internal/provider"
	"ant-queen/internal/store"
)

const (
	// Only batch frames already buffered. Flush before every blocking read.
	maxBatchFrames = 64
	maxBatchBytes  = 64 << 10
)

var errCaptureStream = errors.New("stream capture failed")

// Flush complete frames before the SSE scanner asks the transport for more
// bytes. A partial frame or a quiet upstream must never hold back a response.
type flushBeforeRead struct {
	io.Reader
	flush func() error
}

func (r flushBeforeRead) Read(p []byte) (int, error) {
	if err := r.flush(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

// captureStream keeps upstream/client pairs in wire order. One oversized frame
// is allowed on its own (the scanner enforces the separate 4 MiB frame cap).
func captureStream(src io.Reader, convert func([]byte) ([]byte, error), capture func([]store.CaptureEvent, int) error, send func([]byte) error) error {
	events := make([]store.CaptureEvent, 0, 32)
	frames, size := 0, 0
	var failed error
	flush := func() error {
		if failed != nil || frames == 0 {
			return failed
		}
		if err := capture(events, frames); err != nil {
			failed = errors.Join(errCaptureStream, err)
			return failed
		}
		for _, event := range events {
			if event.Stage == "client_response_event" {
				if err := send(event.Payload); err != nil {
					failed = err
					return err
				}
			}
		}
		clear(events)
		events = events[:0]
		frames, size = 0, 0
		return nil
	}
	err := provider.ReadSSE(flushBeforeRead{src, flush}, func(frame []byte) error {
		if failed != nil {
			return failed
		}
		out, conversionErr := convert(frame)
		if size+len(frame)+len(out) > maxBatchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		frames++
		size += len(frame) + len(out)
		events = append(events, store.CaptureEvent{Stage: "upstream_response_event", Payload: frame})
		if conversionErr == nil && len(out) > 0 {
			events = append(events, store.CaptureEvent{Stage: "client_response_event", Payload: out})
		}
		if conversionErr != nil || frames >= maxBatchFrames || size >= maxBatchBytes {
			if err := flush(); err != nil {
				return err
			}
		}
		return conversionErr
	})
	// Read can return data and EOF together. Preserve complete frames even if
	// the following frame was malformed. Never replay a failed write or commit.
	if flushErr := flush(); flushErr != nil {
		return flushErr
	}
	return err
}
