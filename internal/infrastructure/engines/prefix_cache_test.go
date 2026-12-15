package engines

import (
 "fmt"
 "testing"
)

func prefixProbe(t *testing.T,kind,body string) Metrics {
 t.Helper()
 m,err:=Parse(kind,body);if err!=nil{t.Fatal(err)}
 return m
}
func TestPrefixDeltaConservative(t *testing.T) {
 counters:=func(a,b,c,d int)string{return fmt.Sprintf("vllm:prefix_cache_queries_total{engine=\"0\"} %d\nvllm:prefix_cache_hits_total{engine=\"0\"} %d\nvllm:prefix_cache_queries_total{engine=\"1\"} %d\nvllm:prefix_cache_hits_total{engine=\"1\"} %d\n",a,b,c,d)}
 before:=prefixProbe(t,"vllm",counters(100,50,200,100))
 after:=prefixProbe(t,"vllm",counters(300,200,400,200))
 q,h,ok:=after.PrefixDelta(before);if !ok||q!=400||h!=250{t.Fatalf("bad delta %v %v %v",q,h,ok)}
 for _,body:=range []string{
  counters(10,5,1000,750), // one reset masked by aggregate increase
  counters(100,50,200,100), // idle
  counters(300,300,400,200), // hit delta exceeds query delta
  "vllm:prefix_cache_queries_total{engine=\"0\"} 400\nvllm:prefix_cache_hits_total{engine=\"0\"} 200\n",
  counters(300,200,400,200)+"vllm:prefix_cache_queries_total{engine=\"0\"} 301\n",
  "vllm:prefix_cache_queries_total NaN\nvllm:prefix_cache_hits_total 1\n",
  "vllm:prefix_cache_queries_total 100.5\nvllm:prefix_cache_hits_total 1\n",
 }{
  m:=prefixProbe(t,"vllm","vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n"+body)
  if !m.Idle(){t.Fatal("optional signal damaged existing idle metrics")}
  if _,_,ok:=m.PrefixDelta(before);ok{t.Fatal("invalid delta accepted",body)}
 }
 if _,_,ok:=prefixProbe(t,"sglang",counters(300,200,400,200)).PrefixDelta(before);ok{t.Fatal("other engine metric was misinterpreted")}
}
