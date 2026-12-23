package infrastructure

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

// An operation is one start, stop or restart that Queen sent, or was about to send, to a
// machine. It is written down before anything is sent, so that after a crash Queen knows
// that something may have happened and never sends it twice.
const (
	operationAccepted  = "accepted"
	operationChecking  = "checking"
	operationStopping  = "stopping"
	operationStarting  = "starting"
	operationWaiting   = "waiting_for_engine"
	operationVerifying = "verifying_placement"
	operationUnknown   = "unknown"
	operationSucceeded = "succeeded"
	operationFailed    = "failed"
	operationClosed    = "closed" // an owner checked the machine and ended the uncertainty
)

const (
	operationJournalPurpose = "operation journal"
	operationJournalLimit   = 100
	operationFileLimit      = 1 << 20
)

// OperationOrigin is who asked and through what. Key identifies one intent of the
// person, so that a second click or a retry returns the first operation.
type OperationOrigin struct {
	Actor  string `json:"actor,omitempty"`
	Source string `json:"source"`
	Key    string `json:"key,omitempty"`
}

type Operation struct {
	ID string `json:"id"`
	OperationOrigin
	Action     string         `json:"action"`
	Replica    string         `json:"replica"`
	Node       string         `json:"node"`
	Pool       string         `json:"pool"`
	Definition string         `json:"definition"` // the exact profile the command belongs to
	State      string         `json:"state"`
	Message    string         `json:"message,omitempty"`
	CreatedAt  time.Time      `json:"created_at"`
	UpdatedAt  time.Time      `json:"updated_at"`
	FinishedAt *time.Time     `json:"finished_at,omitempty"`
	BeforePID  int            `json:"before_pid,omitempty"`
	Report     *ServiceReport `json:"report,omitempty"`
}

func (o Operation) finished() bool {
	return o.State == operationSucceeded || o.State == operationFailed || o.State == operationClosed
}

// published leaves out the key: whoever knows it could replay the answer.
func (o Operation) published() Operation {
	o.Key = ""
	return o
}

var operationKey = regexp.MustCompile(`^[A-Za-z0-9-]{16,64}$`)

// operationJournal keeps the newest operations first. Its owner's lock guards it.
type operationJournal struct {
	path         string // empty: kept in memory only
	operations   []*Operation
	storageError string
}

func validateOperationJournal(c Config) error {
	p := c.OperationJournalPath
	if p == "" {
		return nil
	}
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return errors.New("operation_journal_path must be a separate absolute file")
	}
	others := []string{c.SSHKey, c.KnownHosts, c.NodeRegistryPath, c.DeploymentRegistryPath, c.RoutingPolicyPath, c.ConfigurationManagementPath}
	if c.Analytics != nil {
		others = append(others, c.Analytics.HistoryPath)
	}
	if slices.Contains(others, p) {
		return errors.New("operation_journal_path must not share another settings or credential file")
	}
	return nil
}

// loadOperationJournal marks what was still open as unknown: the controller stopped
// while it ran, so only the machine can say how it ended.
func loadOperationJournal(path string, now time.Time) (*operationJournal, error) {
	j := &operationJournal{path: path}
	if path == "" {
		return j, nil
	}
	if err := requirePrivateDirectory(path, operationJournalPurpose); err != nil {
		return nil, err
	}
	b, err := readPrivateFile(path, operationJournalPurpose, operationFileLimit)
	if errors.Is(err, os.ErrNotExist) {
		return j, nil
	}
	if err != nil {
		return nil, err
	}
	if DecodeNodeJSON(bytes.NewReader(b), &j.operations) != nil || len(j.operations) > operationJournalLimit || slices.Contains(j.operations, nil) {
		return nil, errors.New("invalid operation journal")
	}
	for _, o := range j.operations {
		if !o.finished() && o.State != operationUnknown {
			o.State, o.UpdatedAt = operationUnknown, now
			o.Message = "the controller restarted during this operation; checking what happened"
		}
	}
	return j, nil
}

func (j *operationJournal) save() error {
	if j.path == "" {
		return nil
	}
	b, err := json.Marshal(j.operations)
	if err != nil || len(b) > operationFileLimit {
		return errors.New("operation journal is too large")
	}
	return writePrivateFile(j.path, operationJournalPurpose, b)
}

// begin records an operation. When that fails nothing may be sent.
func (j *operationJournal) begin(o *Operation) error {
	previous := j.operations
	next := append([]*Operation{o}, previous...)
	for i := len(next) - 1; i > 0 && len(next) > operationJournalLimit; i-- {
		if next[i].finished() {
			next = slices.Delete(next, i, i+1)
		}
	}
	if len(next) > operationJournalLimit {
		return errors.New("too many unresolved operations")
	}
	j.operations = next
	if err := j.save(); err != nil {
		j.operations = previous
		return err
	}
	return nil
}

// advance moves an operation on. The command has already been decided by then, so a
// failing disk is reported beside the operation and does not undo it.
func (j *operationJournal) advance(o *Operation, state, message string, now time.Time) {
	o.State, o.Message, o.UpdatedAt = state, message, now
	if o.finished() {
		o.FinishedAt = &now
	}
	j.storageError = ""
	if err := j.save(); err != nil {
		j.storageError = err.Error()
	}
}

func (j *operationJournal) find(match func(*Operation) bool) *Operation {
	if j == nil {
		return nil // a Fleet that never sends commands
	}
	if i := slices.IndexFunc(j.operations, match); i >= 0 {
		return j.operations[i]
	}
	return nil
}

// open is the unfinished operation of a replica. There is at most one, because the guard
// refuses the next command until it ends.
func (j *operationJournal) open(replica string) *Operation {
	return j.find(func(o *Operation) bool { return o.Replica == replica && !o.finished() })
}

func newOperation(r *replica, action string, origin OperationOrigin, now time.Time) *Operation {
	return &Operation{ID: rand.Text(), OperationOrigin: origin, Action: action, Replica: r.spec.ID, Node: r.spec.Node,
		Pool: r.spec.Pool, Definition: r.definition, State: operationAccepted, CreatedAt: now, UpdatedAt: now}
}
