package engines

import (
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Parse known Prometheus samples conservatively. Labels can contain whitespace
// and escapes. Reject malformed known series, nonfinite/negative numbers and
// fractional request counts. Do not interpret missing gauges as zero.
var sample = regexp.MustCompile(`^(?:\{(?:[a-zA-Z_][a-zA-Z0-9_]*="(?:[^"\\]|\\["\\n])*"(?:,[a-zA-Z_][a-zA-Z0-9_]*="(?:[^"\\]|\\["\\n])*")*,?)?\})?[ \t]+([^ \t]+)$`)

func Parse(kind, body string) (Metrics, error) {
	c, ok := registry[Name(kind)]
	if !ok || c.running == "" { return Metrics{}, errors.New("unknown metric contract") }
	var m Metrics
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") { continue }
		i := strings.IndexAny(line, "{ \t")
		if i < 0 { i = len(line) }
		name := line[:i]
		var dest **float64
		count, ratio := false, false
		switch {
		case name == c.running: dest, count = &m.Running, true
		case name == c.waiting: dest, count = &m.Waiting, true
		case c.outstanding != "" && name == c.outstanding: dest, count = &m.outstanding, true
		case c.tokens != "" && name == c.tokens: dest = &m.GeneratedTokens
		case c.cache != "" && name == c.cache: dest, ratio = &m.KVCache, true
		default: continue
		}
		match := sample.FindStringSubmatch(line[i:])
		if match == nil { return Metrics{}, errors.New("malformed engine metric") }
		v, err := strconv.ParseFloat(match[1], 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v,0) || v < 0 || (count && math.Trunc(v) != v) || (ratio && v > 1) {
			return Metrics{}, errors.New("invalid engine metric")
		}
		if *dest != nil {
			if ratio { v = math.Max(v, **dest) } else { v += **dest }
		}
		if math.IsInf(v, 0) { return Metrics{}, errors.New("engine metric overflow") }
		*dest = &v
	}
	if Name(kind)=="vllm" { m.prefix=parsePrefixCounters(body) }
	return m, nil
}
