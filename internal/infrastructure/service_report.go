package infrastructure

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// ServiceReport is what a profile's status script says about its service: whether it
// runs, as which process, and on which GPUs. It is the only evidence of placement; the
// device numbers in telemetry may differ from those a container sees.
type ServiceReport struct {
	Unit       string    `json:"unit"`
	State      string    `json:"state"`
	PID        int       `json:"pid"`
	Revision   string    `json:"revision,omitempty"`
	GPUs       []string  `json:"gpus"`       // used by processes of this service
	OtherGPUs  []string  `json:"other_gpus"` // used by processes outside it
	ObservedAt time.Time `json:"observed_at"`
}

const (
	maxProfileDevices      = 16
	serviceReportFreshness = 45 * time.Second
)

var reportToken = regexp.MustCompile(`^[A-Za-z0-9_.:@/+-]{1,256}$`)

func (s ServiceReport) running() bool { return s.State == "active" }

// stopped needs both answers: a unit can be inactive while a process it left behind
// still holds the GPU.
func (s ServiceReport) stopped() bool {
	return (s.State == "inactive" || s.State == "failed") && s.PID == 0 && len(s.GPUs) == 0
}

// parseServiceReport reads the "name=value" lines of a status script. Anything it does
// not understand is an error: a misread report must not count as evidence.
func parseServiceReport(output string, at time.Time) (ServiceReport, error) {
	r := ServiceReport{GPUs: []string{}, OtherGPUs: []string{}, ObservedAt: at}
	pidSeen := false
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		name, value, found := strings.Cut(strings.TrimSpace(line), "=")
		if !found || (value != "" && !reportToken.MatchString(value)) {
			return ServiceReport{}, errors.New("the status script printed an unexpected line")
		}
		switch name {
		case "unit":
			r.Unit = value
		case "state":
			r.State = value
		case "pid":
			pid, err := strconv.Atoi(value)
			if err != nil || pid < 0 {
				return ServiceReport{}, errors.New("the status script printed an invalid pid")
			}
			r.PID, pidSeen = pid, true
		case "revision":
			r.Revision = value
		case "gpu", "other_gpu":
			if !gpuUUID.MatchString(value) {
				return ServiceReport{}, errors.New("the status script printed an invalid GPU UUID")
			}
			if name == "gpu" {
				r.GPUs = append(r.GPUs, value)
			} else {
				r.OtherGPUs = append(r.OtherGPUs, value)
			}
		default:
			return ServiceReport{}, errors.New("the status script printed an unknown field")
		}
	}
	switch r.State {
	case "active", "inactive", "activating", "deactivating", "failed":
	default:
		return ServiceReport{}, errors.New("the status script did not report a known state")
	}
	if r.Unit == "" || !pidSeen {
		return ServiceReport{}, errors.New("the status script did not report its unit and pid")
	}
	return r, nil
}

// supervised is true for a profile whose service and GPUs can be checked on the machine.
// Without it Queen only knows that a command ended and an endpoint answers.
func (r ReplicaConfig) supervised() bool { return r.Status != "" }

func validateSupervision(c Config, r ReplicaConfig) error {
	if r.CommandTimeout < 0 || r.CommandTimeout > 600 || r.LoadTimeout < 0 || r.LoadTimeout > 7200 {
		return errors.New("command_timeout_seconds must be 0–600 and load_timeout_seconds 0–7200")
	}
	if !r.supervised() {
		if len(r.Devices) > 0 || r.ModelRevision != "" {
			return errors.New("devices and model_revision need a status_script to be checked with")
		}
		return nil
	}
	if r.Start == "" || r.Stop == "" || c.OperationJournalPath == "" {
		return errors.New("status_script needs start_script, stop_script and operation_journal_path")
	}
	if len(r.Devices) == 0 || len(r.Devices) > maxProfileDevices {
		return fmt.Errorf("status_script needs 1–%d devices", maxProfileDevices)
	}
	for i, device := range r.Devices {
		if !gpuUUID.MatchString(device) || slices.Contains(r.Devices[:i], device) {
			return errors.New("devices must be different GPU UUIDs")
		}
	}
	if r.ModelRevision != "" && !reportToken.MatchString(r.ModelRevision) {
		return errors.New("invalid model_revision")
	}
	return nil
}

func sameDevices(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(slices.Compact(x), slices.Compact(y))
}

// judgeService says why a running service is not the one its profile describes. A set of
// GPUs counts only when it is complete and nothing else was picked up.
func judgeService(profile ReplicaConfig, report ServiceReport) actionBlock {
	switch {
	case !report.running() || report.PID == 0:
		return actionBlock{"service_not_running", report.Unit + " is " + report.State + " on the machine"}
	case profile.ModelRevision != "" && report.Revision != profile.ModelRevision:
		return actionBlock{"model_revision_mismatch", fmt.Sprintf("the service reports model revision %s, but the profile approves %s", orUnknown(report.Revision), profile.ModelRevision)}
	case len(report.GPUs) == 0:
		return actionBlock{"placement_unverified", "placement unverified: the machine does not show which GPU the service uses"}
	case !sameDevices(profile.Devices, report.GPUs):
		return actionBlock{"placement_mismatch", fmt.Sprintf("the service uses %s, but the profile approves %s", strings.Join(report.GPUs, ", "), strings.Join(profile.Devices, ", "))}
	}
	return actionBlock{}
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// busyDevice is the first approved GPU that a process outside the service is using.
func busyDevice(profile ReplicaConfig, report ServiceReport) string {
	for _, device := range profile.Devices {
		if slices.Contains(report.OtherGPUs, device) {
			return device
		}
	}
	return ""
}
