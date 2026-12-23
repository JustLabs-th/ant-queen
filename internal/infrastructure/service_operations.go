package infrastructure

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"

	"ant-queen/internal/infrastructure/engines"
)

const (
	defaultCommandTimeout = 90 * time.Second
	defaultLoadTimeout    = 10 * time.Minute
	serviceObservePeriod  = 15 * time.Second
	serviceReadTimeout    = 10 * time.Second
	stopConfirmChecks     = 15
)

// errNotSent means SSH never reached the machine, so the command certainly did not run.
var errNotSent = errors.New("SSH could not connect; nothing was sent")

func seconds(configured int, fallback time.Duration) time.Duration {
	if configured == 0 {
		return fallback
	}
	return time.Duration(configured) * time.Second
}

// remoteOutput keeps the start of a command's output and drops the rest: a chatty script
// must neither grow memory nor fail for being chatty.
type remoteOutput struct{ strings.Builder }

func (o *remoteOutput) Write(p []byte) (int, error) {
	if room := 8<<10 - o.Len(); room > 0 {
		o.Builder.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// runRemote runs one operator-configured path over SSH. ssh itself exits 255 both when it
// cannot connect and when the connection breaks later; only the first is errNotSent.
func runRemote(ctx context.Context, connection sshConnection, script string) (string, error) {
	cmd := exec.CommandContext(ctx, "ssh", connection.args(script)...)
	var out, stderr remoteOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 255 && strings.HasPrefix(stderr.String(), "ssh: connect to host ") {
		return "", errNotSent
	}
	return out.String(), err
}

// commandResult is the state an operation is in after its command ended: "" when it
// succeeded. Without an answer from the machine the command may or may not have run.
func commandResult(err error) (state, message string) {
	var exit *exec.ExitError
	interrupted := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		(errors.As(err, &exit) && (exit.ExitCode() < 0 || exit.ExitCode() == 255))
	switch {
	case err == nil:
		return "", ""
	case errors.Is(err, errNotSent):
		return operationFailed, errNotSent.Error()
	case interrupted:
		return operationUnknown, "no answer after the command was sent; checking what happened"
	}
	return operationFailed, "lifecycle script failed; inspect the node"
}

func (f *Fleet) command(r *replica, script string) (state, message string) {
	ctx, cancel := context.WithTimeout(f.ctx, seconds(r.spec.CommandTimeout, defaultCommandTimeout))
	defer cancel()
	return commandResult(f.run(ctx, r.node, script))
}

// observeService asks the machine about the service and keeps the answer as evidence.
func (f *Fleet) observeService(r *replica) (ServiceReport, error) {
	ctx, cancel := context.WithTimeout(f.ctx, serviceReadTimeout)
	defer cancel()
	output, err := f.query(ctx, r.node, r.spec.Status)
	if err != nil {
		return ServiceReport{}, errors.New("the status script did not answer")
	}
	report, err := parseServiceReport(output, time.Now().UTC())
	if err != nil {
		return ServiceReport{}, err
	}
	f.mu.Lock()
	r.service = &report
	f.mu.Unlock()
	return report, nil
}

func (f *Fleet) advance(op *Operation, state, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.operations.advance(op, state, message, time.Now().UTC())
}

// dispatchLocked writes the operation down and only then lets its command run. Caller
// holds f.mu and has passed transitionBlock.
func (f *Fleet) dispatchLocked(r *replica, action string, origin OperationOrigin) (int, error) {
	now := time.Now().UTC()
	replaced := f.operations.open(r.spec.ID)
	op := newOperation(r, action, origin, now)
	if err := f.operations.begin(op); err != nil {
		return 409, errors.New("nothing was sent: " + err.Error())
	}
	if replaced != nil {
		f.operations.advance(replaced, operationFailed, "replaced by a later "+action, now)
	}
	v := &r.view
	switch action {
	case "start":
		v.State = "starting"
	case "restart":
		v.State = "restarting"
		r.requireReady = true
	default:
		v.State = "stopping"
	}
	r.epoch++
	r.service, r.latencies = nil, nil
	v.Ready, v.Error = false, ""
	v.Capabilities, v.Metrics = engines.Capabilities{}, engines.Metrics{}
	go f.lifecycle(r, op)
	return 202, nil
}

func (f *Fleet) lifecycle(r *replica, op *Operation) {
	state, message := f.perform(r, op)
	f.mu.Lock()
	r.epoch++
	v := &r.view
	v.Ready, v.Models = false, []string{}
	v.Capabilities, v.Metrics = engines.Capabilities{}, engines.Metrics{}
	v.State, v.Error = "drained", ""
	switch state {
	case operationSucceeded:
		v.State = "stopped"
	case operationWaiting:
		// Only a legacy static replica takes requests as soon as its script ends. Everything
		// else needs an explicit resume after fresh readiness.
		if op.Action == "start" && !r.profile && !r.requireReady && !r.spec.supervised() {
			v.State = "active"
		}
	default:
		v.Error = message
	}
	f.operations.advance(op, state, message, time.Now().UTC())
	activationLifecycleCompleted(r, op.Action, v.Error)
	f.mu.Unlock()
	if state == operationWaiting {
		f.awaitEngine(r, op)
	}
}

// perform checks and sends the commands of one operation, each at most once.
func (f *Fleet) perform(r *replica, op *Operation) (state, message string) {
	stops := op.Action != "start"
	f.advance(op, operationChecking, "")
	if stops {
		if refusal := f.confirmIdle(r); refusal != "" {
			return operationFailed, refusal
		}
	}
	// For supervised restart, check alternate capacity and cancellation once
	// more after the two fresh idle probes, just before committing the stop.
	if op.Action == "restart" {
		if refusal := f.maintenanceLifecycleGuard(r); refusal != "" {
			return operationFailed, refusal
		}
	}
	if r.spec.supervised() {
		before, err := f.observeService(r)
		if err != nil {
			return operationFailed, "nothing was sent: " + err.Error()
		}
		if !stops {
			if before.running() || before.State == "activating" {
				return operationWaiting, "the service already runs, so no second start was sent"
			}
			if device := busyDevice(r.spec, before); device != "" {
				return operationFailed, device + " is in use by another process; nothing was sent and that work was not stopped"
			}
		}
		f.mu.Lock()
		op.BeforePID = before.PID
		f.mu.Unlock()
	}
	if stops {
		f.advance(op, operationStopping, "")
		if state, message := f.command(r, r.spec.Stop); state != "" {
			return state, message
		}
		if r.spec.supervised() {
			if state, message := f.confirmStopped(r); state != "" {
				return state, message
			}
		}
		if op.Action == "stop" {
			return operationSucceeded, ""
		}
	}
	f.advance(op, operationStarting, "")
	if state, message := f.command(r, r.spec.Start); state != "" {
		return state, message
	}
	return operationWaiting, "the start command ended; waiting for the engine to answer"
}

// confirmIdle checks the engine itself as well as Queen's admissions. Cancelled streams
// can remain active upstream briefly. Unknown or busy engine: refuse.
func (f *Fleet) confirmIdle(r *replica) string {
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	const refusal = "stop/restart refused: engine busy or request metrics unavailable"
	if !f.idle(ctx, r) {
		return refusal
	}
	select {
	case <-ctx.Done():
		return "stop/restart cancelled"
	case <-time.After(2 * time.Second):
	}
	if !f.idle(ctx, r) {
		return refusal
	}
	return ""
}

// confirmStopped waits until the service is inactive and none of its processes is left. A
// smaller amount of used memory proves neither.
func (f *Fleet) confirmStopped(r *replica) (state, message string) {
	var err error
	for range stopConfirmChecks {
		var report ServiceReport
		if report, err = f.observeService(r); err == nil && report.stopped() {
			return "", ""
		}
		if !f.pause() {
			break
		}
	}
	if err != nil {
		return operationUnknown, "the stop command ended, but the machine does not confirm it; checking what happened"
	}
	return operationFailed, "the service still runs after the stop command; inspect the node"
}

func (f *Fleet) pause() bool {
	select {
	case <-f.ctx.Done():
		return false
	case <-time.After(f.checkEvery):
		return true
	}
}

// awaitEngine follows a started service until its engine answers and, when the profile can
// be supervised, until the right model revision and GPUs are proven. It sends nothing.
func (f *Fleet) awaitEngine(r *replica, op *Operation) {
	limit := seconds(r.spec.LoadTimeout, defaultLoadTimeout)
	started := time.Now()
	last := actionBlock{message: "the engine did not answer"}
	for f.pause() {
		f.mu.Lock()
		if f.operations.open(op.Replica) != op {
			f.mu.Unlock()
			return
		}
		answers := ready(r.view, time.Now()) && r.view.ObservedAt.After(started)
		if answers && !r.spec.supervised() {
			f.operations.advance(op, operationSucceeded, "the engine answers; Queen cannot check its GPUs for this profile", time.Now().UTC())
		} else if answers && op.State != operationVerifying {
			f.operations.advance(op, operationVerifying, "the engine answers; checking its model revision and GPUs", time.Now().UTC())
		}
		done := op.finished()
		exited := r.service != nil && r.service.ObservedAt.After(started) && r.service.stopped()
		f.mu.Unlock()
		if done {
			return
		}
		if exited {
			f.finishStart(r, op, ServiceReport{}, actionBlock{"service_not_running", "the service ended while its model was loading; read its log on the machine"})
			return
		}
		if answers {
			if report, err := f.observeService(r); err != nil {
				last = actionBlock{"", err.Error()}
			} else if last = judgeService(r.spec, report); !last.blocked() || last.code == "placement_mismatch" || last.code == "model_revision_mismatch" {
				f.finishStart(r, op, report, last)
				return
			}
		}
		if time.Since(started) > limit {
			f.finishStart(r, op, ServiceReport{}, actionBlock{"load_timeout", last.message + " within " + limit.String()})
			return
		}
	}
}

func (f *Fleet) finishStart(r *replica, op *Operation, report ServiceReport, problem actionBlock) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.operations.open(op.Replica) != op {
		return
	}
	if report.State != "" {
		op.Report = &report
	}
	if problem.blocked() {
		f.operations.advance(op, operationFailed, problem.message+"; the service was left as it is", time.Now().UTC())
		// A legacy replica may already take requests, and its own health decides about that.
		if r.view.State != "active" {
			r.view.Error = problem.message
		}
		return
	}
	f.operations.advance(op, operationSucceeded, "the service runs the approved model on the approved GPUs", time.Now().UTC())
}

// superviseService keeps the evidence of one service fresh. It only reads.
func (f *Fleet) superviseService(ctx context.Context, r *replica) {
	for {
		f.mu.Lock()
		watch := r.visible() && !changingLifecycle(r.view.State)
		f.mu.Unlock()
		if watch {
			_, _ = f.observeService(r) // without an answer the old evidence expires
			f.settleUnknown(r)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(serviceObservePeriod):
		}
	}
}

// unknownVerdict says what a lost command did, or "" while the evidence does not settle it.
func unknownVerdict(op Operation, supervised bool, report ServiceReport, engineAnswers bool) string {
	if !supervised {
		// An answering endpoint proves that something runs, not which process it is; a silent
		// one proves nothing.
		switch {
		case op.Action == "start" && engineAnswers:
			return "started"
		case op.Action == "stop" && engineAnswers:
			return "still_running"
		}
		return ""
	}
	switch {
	case report.running() && op.Action == "start":
		return "started"
	case report.running() && op.Action == "restart" && report.PID != op.BeforePID:
		return "started"
	case report.running():
		return "still_running"
	case report.stopped() && op.Action == "stop":
		return "stopped"
	case report.stopped():
		return "not_running"
	}
	return ""
}

type settling struct {
	verdict string
	at      time.Time
}

// settleUnknown ends an unknown operation once two observations in a row agree. One is not
// enough: the lost command may still have been running during the first. It never sends the
// command again.
func (f *Fleet) settleUnknown(r *replica) {
	f.mu.Lock()
	defer f.mu.Unlock()
	op := f.operations.open(r.spec.ID)
	if op == nil || op.State != operationUnknown {
		r.settling = settling{}
		return
	}
	var report ServiceReport
	at := r.view.ObservedAt
	if r.spec.supervised() {
		if r.service == nil {
			return
		}
		report, at = *r.service, r.service.ObservedAt
	}
	if !at.After(op.UpdatedAt) || at.Equal(r.settling.at) {
		return
	}
	verdict := unknownVerdict(*op, r.spec.supervised(), report, r.view.Ready)
	if verdict == "" || verdict != r.settling.verdict {
		r.settling = settling{verdict, at}
		return
	}
	now := time.Now().UTC()
	r.settling = settling{}
	if report.State != "" {
		op.Report = &report
	}
	r.view.Error = ""
	switch verdict {
	case "started":
		f.operations.advance(op, operationWaiting, "the service did start; waiting for the engine to answer", now)
		go f.awaitEngine(r, op)
	case "stopped":
		r.view.State = "stopped"
		f.operations.advance(op, operationSucceeded, "the service did stop", now)
	case "still_running":
		f.operations.advance(op, operationFailed, "the service was not stopped; the process from before still runs", now)
	case "not_running":
		f.operations.advance(op, operationFailed, "the service is not running", now)
	}
}

// releaseOrphans closes unknown operations whose profile is gone or changed. No later
// observation could be about the service they belonged to.
func (f *Fleet) releaseOrphans(now time.Time) {
	for _, op := range f.operations.operations {
		known := false
		for _, r := range f.replicas {
			known = known || (r.spec.ID == op.Replica && r.definition == op.Definition)
		}
		if op.State == operationUnknown && !known {
			f.operations.advance(op, operationClosed, "the profile was changed or removed, so the outcome cannot be checked", now)
		}
	}
}

func (f *Fleet) Operations() []Operation {
	out := []Operation{}
	if f == nil {
		return out
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.operations != nil {
		for _, op := range f.operations.operations {
			out = append(out, op.published())
		}
	}
	return out
}

func (f *Fleet) journalStatus() (persistent bool, problem string) {
	if f == nil || f.operations == nil {
		return false, ""
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.operations.path != "", f.operations.storageError
}

func (f *Fleet) Operation(id string) (Operation, bool) {
	for _, op := range f.Operations() {
		if op.ID == id {
			return op, true
		}
	}
	return Operation{}, false
}

// SettleOperation handles an unknown operation on request: "recheck" reads the machine
// again now, "close" records that an owner checked it. Neither sends a command.
func (f *Fleet) SettleOperation(id, action string) (int, error) {
	if !ValidOperationAction(id, action) {
		return 400, errors.New("invalid operation action")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	op := f.operations.find(func(o *Operation) bool { return o.ID == id })
	if op == nil {
		return 404, errors.New("operation not found")
	}
	if op.State != operationUnknown {
		return 409, errors.New("the outcome of this operation is not in doubt")
	}
	r := f.findMaintenanceReplica(op.Replica)
	if action == "close" {
		f.operations.advance(op, operationClosed, "an owner checked the machine", time.Now().UTC())
		if r != nil {
			r.view.Error = ""
		}
		return 200, nil
	}
	if r == nil {
		return 409, errors.New("the profile is not registered, so it cannot be checked")
	}
	go func() {
		f.poll(f.ctx, r)
		if r.spec.supervised() {
			_, _ = f.observeService(r)
		}
		f.settleUnknown(r)
	}()
	return 202, nil
}

// ReplicaRequest is what a person asked for in the console.
type ReplicaRequest struct {
	Key string `json:"key,omitempty"`
	// AcceptDowntime confirms that the pool will have nothing left to serve its model.
	AcceptDowntime bool   `json:"accept_downtime,omitempty"`
	Actor          string `json:"-"`
}

// ReplicaResponse names the operation to follow, for an action that sends a command.
type ReplicaResponse struct {
	Accepted    bool   `json:"accepted"`
	OperationID string `json:"operation_id,omitempty"`
}

// ValidOperationAction is what an owner may do about an operation whose outcome is unknown.
func ValidOperationAction(id, action string) bool {
	return ValidIncidentID(id) && (action == "recheck" || action == "close")
}

// lastInPool reports whether draining this replica would leave its pool without another
// one that can serve the same models. Caller holds f.mu.
func (f *Fleet) lastInPool(r *replica, now time.Time) bool {
	if r.view.State != "active" || !ready(r.view, now) {
		return false
	}
	for _, model := range r.view.Models {
		covered := false
		for _, other := range f.replicas {
			covered = covered || (other != r && other.visible() && other.view.Pool == r.view.Pool &&
				exactModel(other.view.Models, model) && f.available(other, now))
		}
		if !covered {
			return true
		}
	}
	return false
}

var lastReplicaBlock = actionBlock{"last_replica", "no other replica in this pool can serve its model; draining it means downtime"}

// Request is Action for the console. The same key returns the same operation, whatever has
// happened since, and draining the last replica needs an explicit yes.
func (f *Fleet) Request(id, action string, request ReplicaRequest) (operationID string, status int, err error) {
	if !ValidReplicaAction(id, action) || (request.Key != "" && !operationKey.MatchString(request.Key)) {
		return "", 400, errors.New("invalid replica action")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if request.Key != "" && needsMachine(action) {
		if op := f.operations.find(func(o *Operation) bool { return o.Key == request.Key }); op != nil {
			if op.Replica != id || op.Action != action || op.Actor != request.Actor {
				return "", 409, errors.New("this request key was already used for something else")
			}
			return op.ID, 202, nil
		}
	}
	if r := f.findMaintenanceReplica(id); r != nil && action == "drain" && !request.AcceptDowntime && f.lastInPool(r, time.Now()) {
		return "", 409, lastReplicaBlock.err()
	}
	status, err = f.consoleActionLocked(id, action, OperationOrigin{Actor: request.Actor, Source: "console", Key: request.Key})
	if err != nil || !needsMachine(action) {
		return "", status, err
	}
	return f.operations.open(id).ID, status, nil
}
