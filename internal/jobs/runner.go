package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"ant-queen/internal/identity"
	"ant-queen/internal/link"
	"ant-queen/internal/store"
)

// Runner starts runs of worker jobs. A run is a session on the worker that queen controls itself: the same access
// check, the owner's policy made to run unattended (store.JobCodexPolicy), the owner's models and limits.
type Runner struct {
	Store *store.Store
	Auth  *identity.Auth
	Link  *link.Handler
	// Mail sends the owner the e-mail after a run; nil sends none.
	Mail func(ctx context.Context, to, subject, body string) error
}

// Trigger is what started a run: its kind (schedule, webhook or manual) and, for a webhook, the call's body and the
// id its caller gave it.
type Trigger struct {
	Kind     string
	Payload  []byte
	Delivery string
}

// Start records a run of `job` and carries it out in the background. When the job is already running, the run is
// recorded as skipped and nothing starts (docs/worker-jobs.md, decision 5).
func (r *Runner) Start(ctx context.Context, job store.Job, trigger Trigger) (store.JobRun, error) {
	run, started, err := r.Store.StartJobRun(ctx, job.ID, trigger.Kind, trigger.Delivery)
	if err != nil || !started {
		return run, err
	}
	go r.carryOut(job, trigger, run)
	return run, nil
}

// carryOut runs the job within its time limit and records how it ended. It outlives the request that started it.
func (r *Runner) carryOut(job store.Job, trigger Trigger, run store.JobRun) {
	ctx, cancel := context.WithTimeout(context.Background(), job.TimeLimit)
	defer cancel()
	t := r.drive(ctx, job, trigger.Payload)
	finish := context.Background()
	if _, err := r.Store.FinishJobRun(finish, run.ID, t.status, t.answer, t.errText, t.thread); err != nil {
		slog.Error("job run not recorded", "job", job.ID, "run", run.ID, "error", err)
	}
	_ = r.Store.Audit(finish, job.OwnerID, "job.run", "job:"+job.ID+" run:"+run.ID+" "+t.status, run.ID)
	r.mailOwner(finish, job, run, t)
	if pausesJob(t.status) {
		if _, err := r.Store.SetJobEnabled(finish, job.ID, false, time.Now()); err != nil {
			slog.Error("refused job not paused", "job", job.ID, "error", err)
		}
		_ = r.Store.Audit(finish, job.OwnerID, "job.paused", "job:"+job.ID+" "+t.errText, run.ID)
	}
}

// mailOwner sends the job's owner the e-mail they chose for how this run ended. A mail that cannot go is logged:
// the run is recorded either way.
func (r *Runner) mailOwner(ctx context.Context, job store.Job, run store.JobRun, t transcript) {
	if r.Mail == nil || !notifies(job.Notify, t.status) {
		return
	}
	owner, err := r.Store.UserIdentity(ctx, job.OwnerID)
	if err != nil || owner.Email == "" {
		slog.Warn("job run not mailed: the owner has no e-mail address", "job", job.ID)
		return
	}
	subject, body := runMail(job, run, t.status, t.errText, t.answer)
	if err := r.Mail(ctx, owner.Email, subject, body); err != nil {
		slog.Warn("job run not mailed", "job", job.ID, "run", run.ID, "error", err)
	}
}

// pausesJob says whether a run that ended so stops its job: a refused run (the owner may no longer drive the
// worker, has no policy there, or the machine will not run it) fails the same way at every trigger until someone
// changes something (docs/worker-jobs.md, decision 1).
func pausesJob(status string) bool { return status == statusRefused }

// drive opens the session, starts the thread and the turn with the job's prompt (and a webhook's payload), and
// follows the turn to its end.
func (r *Runner) drive(ctx context.Context, job store.Job, payload []byte) transcript {
	var t transcript
	who, err := r.Auth.PrincipalOfUser(ctx, job.OwnerID)
	if err != nil {
		t.end(statusRefused, "The job's owner could not be found.")
		return t
	}
	ctl := link.NewPeer()
	defer ctl.Close("the run ended")
	sid, err := r.Link.OpenRun(ctx, who, job.WorkerID, ctl, openID)
	if err != nil {
		var refused *link.Error
		if errors.As(err, &refused) && refused.Code == link.CodeOffline {
			t.end(statusWorkerOffline, refused.Message)
		} else {
			t.end(statusRefused, err.Error())
		}
		return t
	}
	s := &session{hub: r.Link.Hub, id: sid, ctl: ctl, limit: job.TimeLimit}
	defer s.send(link.TypeClose, "", map[string]string{"reason": "the job's run ended"})

	if !s.await(ctx, &t, func() bool { return t.status != "" || s.answered(openID) }) {
		return t
	}
	thread := map[string]any{}
	if job.Folder != "" {
		thread["cwd"] = job.Folder
	}
	if job.Model != "" {
		thread["model"] = job.Model
	}
	s.send(link.TypeRequest, threadID, map[string]any{"method": "thread/start", "params": thread})
	if !s.await(ctx, &t, func() bool { return t.status != "" || t.thread != "" }) {
		return t
	}
	s.send(link.TypeRequest, turnID, map[string]any{"method": "turn/start", "params": map[string]any{"threadId": t.thread, "input": turnInput(job.Prompt, payload)}})
	if s.await(ctx, &t, func() bool { return t.status != "" }) {
		return t
	}
	if t.turn != "" {
		s.send(link.TypeRequest, "interrupt", map[string]any{"method": "turn/interrupt", "params": map[string]string{"threadId": t.thread, "turnId": t.turn}})
	}
	return t
}

// session is the run's side of a session: what it sends, numbered, and what it has received.
type session struct {
	hub      *link.Hub
	id       string
	ctl      *link.Peer
	limit    time.Duration
	sent     uint64
	received uint64
	replied  map[string]bool
}

func (s *session) send(kind, id string, body any) {
	raw, _ := json.Marshal(body)
	s.sent++
	if err := s.hub.FromController(s.id, s.ctl, link.Frame{V: link.Version, T: kind, S: s.id, N: s.sent, A: s.received, ID: id, Body: raw}); err != nil {
		slog.Warn("job run frame refused", "session", s.id, "type", kind, "error", err)
	}
}

func (s *session) answered(id string) bool { return s.replied[id] }

// await reads frames until `done` says so; false when the time limit came first, which it records.
func (s *session) await(ctx context.Context, t *transcript, done func() bool) bool {
	for !done() {
		select {
		case <-ctx.Done():
			t.end(statusTimedOut, "The job reached its time limit of "+s.limit.String()+".")
			return false
		case <-s.ctl.Done():
			t.end(statusInterrupted, "The session ended: "+s.ctl.Reason())
			return false
		case f := <-s.ctl.Out():
			s.take(t, f)
		}
	}
	return true
}

func (s *session) take(t *transcript, f link.Frame) {
	if f.S == s.id && f.N > s.received {
		s.received = f.N
	}
	if f.T == link.TypeResponse {
		if s.replied == nil {
			s.replied = map[string]bool{}
		}
		s.replied[f.ID] = true
	}
	if f.T == link.TypeQuestion {
		// Nobody is there to answer; approvals are `never`, so this is a question no approval covers. Declined,
		// never accepted.
		var question struct{ ID json.RawMessage }
		_ = json.Unmarshal(f.Body, &question)
		s.send(link.TypeAnswer, "", map[string]any{"id": question.ID, "decision": "decline"})
		return
	}
	t.take(f)
}
