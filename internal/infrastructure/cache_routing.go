package infrastructure

import (
 "time"
 "ant-queen/internal/infrastructure/engines"
)

const (
 CacheAwareRouting="cache_aware"
 cacheSampleFreshness=30*time.Second
 minPrefixQueries=128
 maxCacheScoreBonus=.25
)
type prefixCacheSample struct { model string; ratio,queries float64; at time.Time; epoch uint64 }

// Called under f.mu before replacing the previous probe. Epoch, health,
// model and counter continuity are required. One failed/idle scrape clears
// the advisory measurement; a previous high hit rate is not reused.
func (r *replica) observePrefix(m engines.Metrics,models []string,healthy bool,now time.Time) {
 r.prefixSample=prefixCacheSample{}
 if healthy&&r.view.Ready&&r.adapter!=nil&&r.adapter.Name()=="vllm"&&r.prefixEpoch==r.epoch&&len(models)==1&&len(r.view.Models)==1&&models[0]==r.view.Models[0]&&freshAt(r.view.ObservedAt,now,cacheSampleFreshness) {
  if q,h,ok:=m.PrefixDelta(r.view.Metrics);ok&&q>=minPrefixQueries {
   r.prefixSample=prefixCacheSample{model:models[0],ratio:h/q,queries:q,at:now,epoch:r.epoch}
  }
 }
 r.prefixEpoch=r.epoch
}
func (r *replica) cacheObservation(model string,now time.Time)(*float64,*float64) {
 s:=r.prefixSample
 if r.adapter==nil||r.adapter.Name()!="vllm"||s.model!=model||s.epoch!=r.epoch||!freshAt(s.at,now,cacheSampleFreshness)||!validGauge(&s.ratio,true)||s.queries<minPrefixQueries{return nil,nil}
 return &s.ratio,&s.queries
}
