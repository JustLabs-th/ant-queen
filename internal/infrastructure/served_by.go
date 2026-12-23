package infrastructure

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

// Response headers of the pool transport. Only Queen's gateway reads them; it answers its own
// callers with headers of its own.
const (
	servedReplicaHeader   = "X-Queen-Replica"
	servedNodeHeader      = "X-Queen-Node"
	servedOperationHeader = "X-Queen-Operation"
	servedDevicesHeader   = "X-Queen-Devices"
)

// ServedBy says where one request ran, so that it can be traced from its request ID to the
// service, the command that started it and the GPUs it was seen on.
type ServedBy struct {
	Pool    string `json:"pool"`
	Replica string `json:"replica"`
	Node    string `json:"node"`
	// Operation is empty when Queen did not start the process that answered.
	Operation string `json:"operation,omitempty"`
	// Devices is empty unless a recent look at the machine proved the placement.
	Devices []string `json:"devices,omitempty"`
}

func (s ServedBy) writeTo(h http.Header) {
	h.Set(servedReplicaHeader, s.Replica)
	h.Set(servedNodeHeader, s.Node)
	if s.Operation != "" {
		h.Set(servedOperationHeader, s.Operation)
	}
	if len(s.Devices) > 0 {
		h.Set(servedDevicesHeader, strings.Join(s.Devices, ","))
	}
}

// removeServedBy drops what an engine may have sent under the same names.
func removeServedBy(h http.Header) {
	for _, name := range []string{servedReplicaHeader, servedNodeHeader, servedOperationHeader, servedDevicesHeader} {
		h.Del(name)
	}
}

// ReadServedBy reads the answer of a pool. It is false when no replica was chosen, or when the
// controller is too old to say.
func ReadServedBy(pool string, h http.Header) (ServedBy, bool) {
	s := ServedBy{Pool: pool, Replica: h.Get(servedReplicaHeader), Node: h.Get(servedNodeHeader)}
	if !nodeID.MatchString(s.Pool) || !nodeID.MatchString(s.Replica) || !nodeID.MatchString(s.Node) {
		return ServedBy{}, false
	}
	if id := h.Get(servedOperationHeader); ValidIncidentID(id) {
		s.Operation = id
	}
	if raw := h.Get(servedDevicesHeader); raw != "" {
		devices := strings.Split(raw, ",")
		invalid := func(d string) bool { return !gpuUUID.MatchString(d) }
		if len(devices) <= maxProfileDevices && !slices.ContainsFunc(devices, invalid) {
			s.Devices = devices
		}
	}
	return s, true
}

// servedBy is the evidence for a request that was just admitted to r.
func (f *Fleet) servedBy(r *replica, now time.Time) ServedBy {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := ServedBy{Pool: r.spec.Pool, Replica: r.spec.ID, Node: r.spec.Node, Operation: f.startedBy(r)}
	if r.spec.supervised() && !r.evidenceBlock(now).blocked() {
		s.Devices = slices.Clone(r.service.GPUs)
	}
	return s
}

// startedBy is the operation that started what runs now, or "" when Queen cannot tell: the last
// command was no successful start, it belonged to another profile, or the process has been
// replaced since. Caller holds f.mu.
func (f *Fleet) startedBy(r *replica) string {
	last := f.operations.find(func(o *Operation) bool { return o.Replica == r.spec.ID })
	if last == nil || last.State != operationSucceeded || last.Action == "stop" || last.Definition != r.definition {
		return ""
	}
	if last.Report != nil && r.service != nil && last.Report.PID != r.service.PID {
		return ""
	}
	return last.ID
}
