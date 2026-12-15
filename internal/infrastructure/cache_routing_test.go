package infrastructure

import (
 "fmt"
 "strings"
 "testing"
 "time"

 "ant-queen/internal/infrastructure/engines"
)

func testPrefixMetrics(t *testing.T,q,h int) engines.Metrics {
 t.Helper()
 m,err:=engines.Parse("vllm",fmt.Sprintf("vllm:num_requests_running 0\nvllm:num_requests_waiting 0\nvllm:kv_cache_usage_perc 0.2\nvllm:prefix_cache_queries_total %d\nvllm:prefix_cache_hits_total %d\n",q,h))
 if err!=nil{t.Fatal(err)};return m
}
func TestCacheAwareRoutingBoundedPreference(t *testing.T) {
 f:=routingFleet(t);now:=time.Now().UTC()
 for i,r:=range f.replicas {
  prior:=testPrefixMetrics(t,100,0)
  r.observePrefix(prior,[]string{"model"},true,now.Add(-time.Second))
  r.view.Metrics=prior;r.view.ObservedAt=now.Add(-time.Second)
  next:=testPrefixMetrics(t,500,40+320*i)
  r.observePrefix(next,[]string{"model"},true,now)
  r.view.Metrics=next;r.view.ObservedAt=now
 }
 f.policies["pool"]=RoutingPolicy{Strategy:CacheAwareRouting}
 d,_:=f.PreviewRouting("pool","model",false)
 a,b:=candidateByID(t,d,"r0"),candidateByID(t,d,"r1")
 if d.Selected!="r1"||a.PrefixHitRatio==nil||b.PrefixHitRatio==nil||*a.PrefixHitRatio!=.1||*b.PrefixHitRatio!=.9||!strings.Contains(strings.Join(d.Signals,","),"prefix_cache_hit_ratio"){t.Fatalf("bad cache routing %+v",d)}
 f.replicas[1].view.InFlight=1
 d,_=f.PreviewRouting("pool","model",false)
 if d.Selected!="r0"{t.Fatal("cache overrode meaningful load difference")}
 f.replicas[1].view.InFlight=0
 f.replicas[1].prefixSample.at=now.Add(-time.Minute)
 d,_=f.PreviewRouting("pool","model",false)
 if d.Selected!="r0"||strings.Contains(strings.Join(d.Signals,","),"prefix_cache_hit_ratio"){t.Fatal("stale cache biased routing")}
 f.replicas[1].prefixSample.at=now
 f.replicas[1].epoch++
 d,_=f.PreviewRouting("pool","model",false)
 if candidateByID(t,d,"r1").PrefixHitRatio!=nil{t.Fatal("old lifecycle epoch retained")}
 f.replicas[1].epoch--
 f.policies["pool"]=RoutingPolicy{Strategy:CacheAwareRouting,MaxKVRatio:.3}
 f.replicas[1].view.Metrics.KVCache=metric(.5)
 d,_=f.PreviewRouting("pool","model",false)
 if d.Selected!="r0"||candidateByID(t,d,"r1").Reason!="kv_limit"{t.Fatal("pressure gate bypassed")}
 f.policies["pool"]=RoutingPolicy{Strategy:AdaptiveRouting}
 f.replicas[1].view.Metrics.KVCache=metric(.2)
 d,_=f.PreviewRouting("pool","model",false)
 if d.Selected!="r0"||strings.Contains(strings.Join(d.Signals,","),"prefix_cache_hit_ratio"){t.Fatal("legacy adaptive changed")}
}
func TestCacheObservationResetAndModelScope(t *testing.T) {
 f:=routingFleet(t);r:=f.replicas[0];now:=time.Now().UTC()
 base:=testPrefixMetrics(t,100,50)
 r.observePrefix(base,[]string{"model"},true,now.Add(-time.Second));r.view.Metrics=base;r.view.ObservedAt=now.Add(-time.Second)
 next:=testPrefixMetrics(t,500,350)
 r.observePrefix(next,[]string{"model"},true,now)
 if ratio,_:=r.cacheObservation("model",now);ratio==nil||*ratio!=.75{t.Fatal("expected observed delta")}
 if ratio,_:=r.cacheObservation("different",now);ratio!=nil{t.Fatal("model leaked")}
 r.view.Metrics=next;r.view.ObservedAt=now
 r.observePrefix(testPrefixMetrics(t,600,400),[]string{"model"},true,now.Add(time.Second))
 if ratio,_:=r.cacheObservation("model",now.Add(time.Second));ratio!=nil{t.Fatal("low query volume used")}
 r.observePrefix(testPrefixMetrics(t,900,600),[]string{"model","another"},true,now.Add(time.Second))
 if ratio,_:=r.cacheObservation("model",now.Add(time.Second));ratio!=nil{t.Fatal("multi-model metric used")}
 r.observePrefix(testPrefixMetrics(t,900,600),[]string{"model"},false,now.Add(time.Second))
 if ratio,_:=r.cacheObservation("model",now.Add(time.Second));ratio!=nil{t.Fatal("unhealthy cache used")}
}
