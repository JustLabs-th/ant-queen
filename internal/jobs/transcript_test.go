package jobs

import (
	"encoding/json"
	"testing"

	"ant-queen/internal/link"
)

func frame(kind, id, body string) link.Frame {
	return link.Frame{T: kind, ID: id, Body: json.RawMessage(body)}
}

func event(method, params string) link.Frame {
	return frame(link.TypeEvent, "", `{"method":"`+method+`","params":`+params+`}`)
}

func TestARunEndsWithTheTurnAndKeepsTheLastAgentMessage(t *testing.T) {
	var run transcript
	for _, f := range []link.Frame{
		frame(link.TypeWelcome, openID, `{"session":"ses_1"}`),
		frame(link.TypeResponse, openID, `{"result":{"engine":"codex"}}`),
		frame(link.TypeResponse, threadID, `{"result":{"thread":{"id":"th_1"}}}`),
		frame(link.TypeResponse, turnID, `{"result":{"turn":{"id":"tu_1","status":"inProgress"}}}`),
		event("item/agentMessage/delta", `{"itemId":"m1","delta":"Looking"}`),
		event("item/agentMessage/delta", `{"itemId":"m2","delta":"Build "}`),
		event("item/agentMessage/delta", `{"itemId":"m2","delta":"passed."}`),
	} {
		run.take(f)
	}
	if run.status != "" || run.thread != "th_1" || run.turn != "tu_1" || run.answer != "Build passed." {
		t.Fatalf("while the turn runs: %+v", run)
	}
	run.take(event("item/completed", `{"item":{"type":"agentMessage","text":"Build passed. 3 tests."}}`))
	run.take(event("turn/completed", `{"turn":{"id":"tu_1","status":"completed"}}`))
	if run.status != statusCompleted || run.answer != "Build passed. 3 tests." || run.errText != "" {
		t.Fatalf("completed: %+v", run)
	}
	run.take(frame(link.TypeClose, "", `{"reason":"later"}`))
	if run.status != statusCompleted {
		t.Fatal("the first ending counts")
	}
}

func TestHowARunCanFail(t *testing.T) {
	for name, c := range map[string]struct {
		frame       link.Frame
		status, why string
	}{
		"the worker will not start Codex": {frame(link.TypeResponse, openID, `{"error":{"message":"this machine allows only on-request"}}`), statusRefused, "this machine allows only on-request"},
		"the thread is refused":           {frame(link.TypeResponse, threadID, `{"error":{"message":"no such folder"}}`), statusFailed, "no such folder"},
		"the turn fails":                  {event("turn/completed", `{"turn":{"status":"failed","error":{"message":"model unavailable"}}}`), statusFailed, "model unavailable"},
		"the turn is interrupted":         {event("turn/completed", `{"turn":{"status":"interrupted"}}`), statusInterrupted, "The turn was interrupted."},
		"queen ends the session":          {frame(link.TypeClose, "", `{"reason":"your Drones policy changed"}`), statusInterrupted, "The session ended: your Drones policy changed"},
		"queen refuses a frame":           {frame(link.TypeError, "", `{"code":"rate_limited","message":"too many requests"}`), statusFailed, "too many requests"},
	} {
		var run transcript
		run.take(c.frame)
		if run.status != c.status || run.errText != c.why {
			t.Errorf("%s: %q %q", name, run.status, run.errText)
		}
	}
}
