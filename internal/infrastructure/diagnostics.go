package infrastructure

import (
	"regexp"
	"strings"
)

type NetworkInterface struct {
	Name string `json:"name"`
	State string `json:"state"`
	SpeedMbps *float64 `json:"speed_mbps"`
}
type Diagnostics struct {
	Kernel string `json:"kernel,omitempty"`
	Driver string `json:"driver,omitempty"`
	Interfaces []NetworkInterface `json:"interfaces"`
	RDMA []string `json:"rdma"`
}

// Fixed Linux read-only inventory; no addresses, arbitrary targets, or remote writes.
const diagnosticsScript = `
echo DIAGNOSTICS
printf 'kernel '; uname -r
driver=$(nvidia-smi --query-gpu=driver_version --format=csv,noheader 2>/dev/null | head -n 1)
printf 'driver %s\n' "$driver"
for dev in /sys/class/net/*; do
  [ -e "$dev" ] || continue
  name=${dev##*/}
  [ "$name" = lo ] && continue
  state=$(cat "$dev/operstate" 2>/dev/null)
  speed=$(cat "$dev/speed" 2>/dev/null)
  printf 'net %s %s %s\n' "$name" "${state:-unknown}" "${speed:--1}"
done
for dev in /sys/class/infiniband/*; do
  [ -e "$dev" ] || continue
  printf 'rdma %s\n' "${dev##*/}"
done
`

var diagnosticToken = regexp.MustCompile(`^[A-Za-z0-9_.:+@-]{1,128}$`)

func (d *Diagnostics) parse(line string) {
	f := strings.Fields(line)
	if len(f) < 2 || !diagnosticToken.MatchString(f[1]) { return }
	switch f[0] {
	case "kernel":
		if len(f) == 2 { d.Kernel = f[1] }
	case "driver":
		if len(f) == 2 { d.Driver = f[1] }
	case "rdma":
		if len(f) == 2 && len(d.RDMA) < 64 { d.RDMA = append(d.RDMA, f[1]) }
	case "net":
		if len(f) != 4 || len(d.Interfaces) >= 64 { return }
		switch f[2] {
		case "up", "down", "unknown", "dormant", "notpresent", "lowerlayerdown", "testing":
		default: return
		}
		d.Interfaces = append(d.Interfaces, NetworkInterface{Name:f[1], State:f[2], SpeedMbps:number(f[3])})
	}
}
