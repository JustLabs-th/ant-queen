package engines

import (
 "crypto/sha256"
 "math"
 "strconv"
 "strings"
)

const maxPrefixSeries=64
const maxExactCounter=float64(1<<53)
type prefixCounters struct { queries,hits float64; hasQueries,hasHits bool }
type prefixMetricSet struct { series map[[32]byte]prefixCounters }

// Optional vLLM v1 counters, in queried/cached tokens. Do not accept
// request counters, histograms, deprecated aliases or external-cache counters.
// A malformed optional counter invalidates only this optimization signal.
func parsePrefixCounters(body string) *prefixMetricSet {
 out:=map[[32]byte]prefixCounters{}
 for _,line:=range strings.Split(body,"\n") {
  line=strings.TrimSpace(line)
  i:=strings.IndexAny(line,"{ \t");if i<0{continue}
  name:=line[:i]
  if name!="vllm:prefix_cache_queries_total"&&name!="vllm:prefix_cache_hits_total"{continue}
  match:=sample.FindStringSubmatch(line[i:]);if match==nil{return nil}
  v,err:=strconv.ParseFloat(match[1],64)
  if err!=nil||math.IsNaN(v)||math.IsInf(v,0)||v<0||v>=maxExactCounter||math.Trunc(v)!=v{return nil}
  // Compare exact label sets as emitted. A label ordering change conservatively
  // invalidates the next delta. Never retain or expose raw labels.
  labels:=strings.TrimSpace(strings.TrimSuffix(line[i:],match[1]))
  id:=sha256.Sum256([]byte(labels))
  p,exists:=out[id];if !exists&&len(out)>=maxPrefixSeries{return nil}
  if name=="vllm:prefix_cache_queries_total"{if p.hasQueries{return nil};p.queries,p.hasQueries=v,true}else{if p.hasHits{return nil};p.hits,p.hasHits=v,true}
  out[id]=p
 }
 for _,p:=range out{if !p.hasQueries||!p.hasHits||p.hits>p.queries{return nil}}
 if len(out)==0{return nil}
 return &prefixMetricSet{series:out}
}

// PrefixDelta returns deltas only for identical series sets and monotonic
// counters. A disappearing/reset series is never disguised by aggregation.
func (m Metrics) PrefixDelta(previous Metrics)(queries,hits float64,ok bool) {
 if m.prefix==nil||previous.prefix==nil||len(m.prefix.series)!=len(previous.prefix.series){return 0,0,false}
 for id,p:=range m.prefix.series {
  old,exists:=previous.prefix.series[id]
  if !exists||p.queries<old.queries||p.hits<old.hits{return 0,0,false}
  q,h:=p.queries-old.queries,p.hits-old.hits
  if h>q{return 0,0,false}
  queries+=q;hits+=h
 }
 if queries<=0||queries>=maxExactCounter||hits>queries{return 0,0,false}
 return queries,hits,true
}
