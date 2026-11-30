// Package link is the relay between ant-drones and ant-worker (docs/worker-link.md). It authorises,
// records and forwards frames; it does not interpret what is inside them.
package link

import (
	"encoding/json"
	"errors"
	"time"
)

// Protocol versions this queen speaks.
const (
	Version    = 1
	MinVersion = 1
)

// Limits (docs/worker-link.md, sections 4 and 9).
const (
	MaxFrameBytes      = 1 << 20
	MaxSessionsPerWork = 16
	MaxRequestsPerMin  = 100
	ReplayFrames       = 2000
	ReplayAge          = 10 * time.Minute
	// ResumeWindow is how long a session survives with one side gone.
	ResumeWindow = 10 * time.Minute
	PingEvery    = 20 * time.Second
	DeadAfter    = 60 * time.Second
	HelloWithin  = 10 * time.Second
	// AccessRecheck is how long a decision "may this person drive this worker" is trusted on one connection.
	AccessRecheck = 5 * time.Second
)

// Frame types.
const (
	TypeHello    = "hello"
	TypeWelcome  = "welcome"
	TypeOpen     = "open"
	TypeRequest  = "request"
	TypeResponse = "response"
	TypeEvent    = "event"
	TypeQuestion = "question"
	TypeAnswer   = "answer"
	TypeGrant    = "grant"
	TypeClose    = "close"
	TypePing     = "ping"
	TypePong     = "pong"
	TypeError    = "error"
)

// Error codes carried by an `error` frame.
const (
	CodeUnauthorized = "unauthorized"
	CodeForbidden    = "forbidden"
	CodeNoSuchWorker = "no_such_worker"
	CodeOffline      = "worker_offline"
	CodeTooLarge     = "too_large"
	CodeVersion      = "version"
	CodeRateLimited  = "rate_limited"
	CodeSequence     = "sequence"
	CodeNoSession    = "no_session"
	CodeBadFrame     = "bad_frame"
	CodeBusy         = "busy"
)

// Frame is one message on a link. Within a session each side numbers its own frames from 1 (N) and
// acknowledges the other side's by putting the highest number it has received in A.
type Frame struct {
	V    int             `json:"v"`
	T    string          `json:"t"`
	S    string          `json:"s,omitempty"`
	N    uint64          `json:"n,omitempty"`
	A    uint64          `json:"a,omitempty"`
	ID   string          `json:"id,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

// errorFrame is queen's own `error` frame.
func errorFrame(session, id, code, message string) Frame {
	b, _ := json.Marshal(map[string]string{"code": code, "message": message})
	return Frame{V: Version, T: TypeError, S: session, ID: id, Body: b}
}

// Hello is the body of the first frame each way.
type Hello struct {
	// Versions the sender speaks.
	Versions struct {
		Min int `json:"min"`
		Max int `json:"max"`
	} `json:"versions"`
	// Worker side.
	ID     string `json:"id,omitempty"`
	Secret string `json:"secret,omitempty"`
	// Resume lists sessions a reconnecting side wants to continue: A is the highest frame it received.
	Resume []Resume `json:"resume,omitempty"`
}

// Resume names a session to continue and the last frame the sender saw from the other side.
type Resume struct {
	S string `json:"s"`
	A uint64 `json:"a"`
}

// negotiate picks the highest version both sides speak.
func negotiate(h Hello) (int, error) {
	hi := min(h.Versions.Max, Version)
	lo := max(h.Versions.Min, MinVersion)
	if h.Versions.Max == 0 || hi < lo {
		return 0, errors.New("no protocol version in common")
	}
	return hi, nil
}

// fromController and fromWorker say which types each side may send inside a session.
func fromController(t string) bool {
	switch t {
	case TypeRequest, TypeAnswer, TypeClose:
		return true
	}
	return false
}

func fromWorker(t string) bool {
	switch t {
	case TypeResponse, TypeEvent, TypeQuestion, TypeClose:
		return true
	}
	return false
}
