package infrastructure

import (
 "crypto/sha256"
 "encoding/binary"
 "sort"
 "time"

 "ant-queen/internal/infrastructure/engines"
)

// Both switches default to false. Only static operator configuration can
// change the routing gate; the management action only requests probes.
type QualificationRoutingConfig struct {
 RequirePassed bool `json:"require_passed"`
 AutoRevalidate bool `json:"auto_revalidate"`
}
type qualificationEvidence struct {
 stamp, referenceStamp qualificationStamp
 signature [32]byte
 revision uint64
 checkedAt time.Time
}
type QualificationRoutingView struct {
 RequirePassed bool `json:"require_passed"`
 AutoRevalidate bool `json:"auto_revalidate"`
 Replicas []QualificationEligibility `json:"replicas"`
}
type QualificationEligibility struct {
 Replica string `json:"replica"`
 Passed bool `json:"passed"`
 Reason string `json:"reason,omitempty"`
 ValidUntil *time.Time `json:"valid_until,omitempty"`
}
const qualificationRenewal=2*time.Minute

func (s *schedulingPool) qualificationRouting()*QualificationRoutingConfig{
 if s.policy.TokenAdmission==nil{return nil}
 return s.policy.TokenAdmission.QualificationRouting
}
func (s *schedulingPool) requireQualification()bool{
 q:=s.qualificationRouting();return q!=nil&&q.RequirePassed
}

// A bounded, RAM-only signature of fixed synthetic reference fixtures. No
// customer inputs, raw token IDs, or engine response bodies are retained.
func qualificationSignature(baseline []engines.PromptFingerprint)[32]byte{
 h:=sha256.New()
 var b [8]byte
 for _,fp:=range baseline{
  h.Write(fp.Digest[:])
  binary.BigEndian.PutUint64(b[:],uint64(fp.Count));h.Write(b[:])
  binary.BigEndian.PutUint64(b[:],uint64(fp.MaxModelLen));h.Write(b[:])
 }
 var out [32]byte;copy(out[:],h.Sum(nil));return out
}

// Publish each completed result atomically with the advisory report. A skipped
// check is not a failure; existing evidence still expires independently.
func (f *Fleet) recordQualificationEvidenceLocked(s *schedulingPool,run *QualificationRun,res QualificationResult,reference qualificationStamp,baseline []engines.PromptFingerprint,now time.Time){
 if s.revision!=run.Revision||!f.lifecycleScopeValidLocked(run.Pool,run.lifecycle,now){return}
 if res.State=="error"||res.State=="mismatch"{
  if res.Replica==run.Reference{s.qualificationEvidence=nil}else{delete(s.qualificationEvidence,res.Replica)}
  return
 }
 if res.State!="passed"||!f.qualificationRunCurrentLocked(run,run.Reference,reference,now)||!f.qualificationRunCurrentLocked(run,res.Replica,res.stamp,now){return}
 signature:=qualificationSignature(baseline)
 old,ok:=s.qualificationEvidence[run.Reference]
 if res.Replica==run.Reference{
  if !ok||old.signature!=signature||old.stamp!=reference||old.revision!=run.Revision{
   s.qualificationEvidence=map[string]qualificationEvidence{}
  }
 }else if !ok||old.signature!=signature||old.stamp!=reference||old.revision!=run.Revision{return}
 s.qualificationEvidence[res.Replica]=qualificationEvidence{stamp:res.stamp,referenceStamp:reference,signature:signature,revision:run.Revision,checkedAt:now}
}

func (f *Fleet) qualificationEvidenceReasonLocked(pool string,s *schedulingPool,id string,now time.Time)string{
 ref:=s.policy.TokenAdmission.ReferenceReplica
 model:=s.policy.Replicas[ref].Model
 reference,ok:=s.qualificationEvidence[ref]
 if !ok||reference.revision!=s.revision||!now.Before(reference.checkedAt.Add(qualificationTTL))||!f.qualificationCurrentLocked(pool,ref,model,reference.stamp,now){return "reference_not_qualified"}
 ev,ok:=s.qualificationEvidence[id]
 if !ok{return "not_qualified"}
 if ev.revision!=s.revision||ev.referenceStamp!=reference.stamp||ev.signature!=reference.signature||!now.Before(ev.checkedAt.Add(qualificationTTL))||!f.qualificationCurrentLocked(pool,id,model,ev.stamp,now){return "qualification_stale"}
 return ""
}
func (f *Fleet) hasQualifiedWorkloadLocked(pool string,s *schedulingPool,w schedulingWork,now time.Time)bool{
 if !s.requireQualification(){return true}
 for id,cap:=range s.policy.Replicas{
  if workloadFits(cap,w)&&f.qualificationEvidenceReasonLocked(pool,s,id,now)==""{return true}
 }
 return false
}
func (f *Fleet) qualificationRoutingViewLocked(pool string,s *schedulingPool,now time.Time)*QualificationRoutingView{
 q:=s.qualificationRouting();if q==nil{return nil}
 v:=&QualificationRoutingView{RequirePassed:q.RequirePassed,AutoRevalidate:q.AutoRevalidate,Replicas:[]QualificationEligibility{}}
 for id:=range s.policy.Replicas{
  why:=f.qualificationEvidenceReasonLocked(pool,s,id,now)
  entry:=QualificationEligibility{Replica:id,Passed:why=="",Reason:why}
  if entry.Passed{
   ref:=s.policy.TokenAdmission.ReferenceReplica
   expiry:=s.qualificationEvidence[id].checkedAt.Add(qualificationTTL)
   refExpiry:=s.qualificationEvidence[ref].checkedAt.Add(qualificationTTL)
   if refExpiry.Before(expiry){expiry=refExpiry}
   entry.ValidUntil=&expiry
  }
  v.Replicas=append(v.Replicas,entry)
 }
 sort.Slice(v.Replicas,func(i,j int)bool{return v.Replicas[i].Replica<v.Replicas[j].Replica})
 return v
}

// Same bounded runner as the manual owner action. Automatic work is limited
// to configured pools, ready members, idle capacity, and a per-pool retry
// interval. Rotate after the last start to avoid starving other pools.
func (f *Fleet) reconcileQualification(){
 f.mu.Lock();defer f.mu.Unlock()
 now:=time.Now()
 f.refreshRolloutsLocked(now)
 if f.qualificationRunning||now.Sub(f.lastQualification)<qualificationCooldown||f.ctx==nil||f.ctx.Err()!=nil{return}
 pools:=[]string{}
 for pool,s:=range f.scheduler{if q:=s.qualificationRouting();q!=nil&&(q.AutoRevalidate||q.RequirePassed){pools=append(pools,pool)}}
 sort.Strings(pools)
 start:=sort.Search(len(pools),func(i int)bool{return pools[i]>f.lastQualificationPool})
 for i:=0;i<len(pools);i++{
  pool:=pools[(start+i)%len(pools)];s:=f.scheduler[pool]
  if l,ids:=f.lifecycleQualificationWorkLocked(pool,s,now);l!=nil{
   if !l.preflight&&s.qualification!=nil&&now.Sub(s.qualification.StartedAt)<qualificationRenewal{continue}
   if status,_:=f.startScopedQualificationLocked(pool,s.revision,l.kind,l,ids);status==202{return}
   continue
  }
  if !s.qualificationRouting().AutoRevalidate|| (s.qualification!=nil&&now.Sub(s.qualification.StartedAt)<qualificationRenewal){continue}
  config:=s.policy.TokenAdmission
  model:=s.policy.Replicas[config.ReferenceReplica].Model
  needed:=false
  for id:=range s.policy.Replicas{
   r:=f.qualificationReplicaLocked(pool,id)
   if !f.qualificationCurrentLocked(pool,id,model,qualificationIdentity(r),now){continue}
   if f.qualificationEvidenceReasonLocked(pool,s,id,now)!=""||!now.Before(s.qualificationEvidence[id].checkedAt.Add(qualificationTTL-qualificationRenewal)){needed=true;break}
  }
  if needed{if status,_:=f.startQualificationLocked(pool,s.revision,"automatic");status==202{return}}
 }
}
