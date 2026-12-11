// Package jobs runs worker jobs (docs/worker-jobs.md): queen opens a session on the worker as the job's owner, sends
// the prompt, follows the turn to its end and records how it went.
package jobs

import (
	"encoding/json"
	"strings"

	"ant-queen/internal/link"
)

// How a run can end, as job_runs records it.
const (
	statusCompleted     = "completed"
	statusFailed        = "failed"
	statusInterrupted   = "interrupted"
	statusTimedOut      = "timed_out"
	statusWorkerOffline = "worker_offline"
	statusRefused       = "refused"
)

// The ids of the run's own requests to the worker.
const (
	openID   = "open"
	threadID = "thread"
	turnID   = "turn"
)

// transcript follows the frames the worker sends during a run and says what the run came to. It knows nothing of
// sockets or the database: it is fed frames and read.
type transcript struct {
	status   string // empty while the run goes on
	errText  string
	thread   string
	turn     string
	answer   string
	message  string // the agent message being streamed
	streamed string // the item it belongs to
}

// take reads one frame from the worker (or from queen about the session).
func (t *transcript) take(f link.Frame) {
	switch f.T {
	case link.TypeResponse:
		t.response(f)
	case link.TypeEvent:
		t.event(f.Body)
	case link.TypeClose:
		var closed struct{ Reason string }
		_ = json.Unmarshal(f.Body, &closed)
		t.end(statusInterrupted, "The session ended: "+closed.Reason)
	case link.TypeError:
		var refused struct{ Code, Message string }
		_ = json.Unmarshal(f.Body, &refused)
		t.end(statusFailed, refused.Message)
	}
}

func (t *transcript) response(f link.Frame) {
	var answer struct {
		Result json.RawMessage
		Error  *struct{ Message string }
	}
	_ = json.Unmarshal(f.Body, &answer)
	if answer.Error != nil {
		status := statusFailed
		if f.ID == openID {
			status = statusRefused // the worker would not start Codex under this policy
		}
		t.end(status, answer.Error.Message)
		return
	}
	var result struct {
		Thread struct{ ID string }
		Turn   struct{ ID string }
	}
	_ = json.Unmarshal(answer.Result, &result)
	switch f.ID {
	case threadID:
		t.thread = result.Thread.ID
	case turnID:
		t.turn = result.Turn.ID
	}
}

func (t *transcript) event(raw json.RawMessage) {
	var event struct {
		Method string
		Params struct {
			ItemID string
			Delta  string
			Item   struct{ Type, Text string }
			Turn   struct {
				Status string
				Error  *struct{ Message string }
			}
		}
	}
	_ = json.Unmarshal(raw, &event)
	switch event.Method {
	case "item/agentMessage/delta":
		if event.Params.ItemID != t.streamed {
			t.streamed, t.message = event.Params.ItemID, ""
		}
		t.message += event.Params.Delta
		t.answer = t.message
	case "item/completed":
		if event.Params.Item.Type == "agentMessage" {
			t.answer = event.Params.Item.Text
		}
	case "turn/completed":
		turn := event.Params.Turn
		switch {
		case turn.Status == "completed":
			t.end(statusCompleted, "")
		case turn.Status == "interrupted":
			t.end(statusInterrupted, "The turn was interrupted.")
		case turn.Error != nil:
			t.end(statusFailed, turn.Error.Message)
		default:
			t.end(statusFailed, "The turn ended as "+turn.Status+".")
		}
	}
}

// end records how the run ended; the first ending counts.
func (t *transcript) end(status, errText string) {
	if t.status == "" {
		t.status, t.errText = status, strings.TrimSpace(errText)
	}
}
