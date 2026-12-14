package infrastructure

import (
	"testing"
	"time"

	"ant-queen/internal/infrastructure/engines"
)
func TestScalingPlanAndHysteresis(t *testing.T) {
	p:=ScalingPlan{MinReplicas:1,MaxReplicas:2,HighPercent:80,LowPercent:30,CooldownSeconds:30,WindowMinutes:5}
	if ValidateScalingPlan(p)!=nil || scalingDirection(p,80,0)!=1 || scalingDirection(p,10,1)!=1 || scalingDirection(p,30,0)!=-1 || scalingDirection(p,50,0)!=0 {t.Fatal("invalid hysteresis")}
	p.LowPercent=70
	if ValidateScalingPlan(p)==nil {t.Fatal("accepted overlapping thresholds")}
	if ValidScalingAction("pool","start",ScalingDraft{Plan:&p,Acknowledge:true}) {t.Fatal("accepted invalid plan")}
}
func TestScalingFreshSamplesAndSafeDrain(t *testing.T) {
	now:=time.Now().UTC()
	zero:=float64(0)
	makeReplica:=func(id,state string)*replica {
		u,err:=Origin("http://"+id+":8000")
		if err!=nil {t.Fatal(err)}
		return &replica{origin:u,spec:ReplicaConfig{ID:id,MaxInFlight:4},view:ReplicaView{ID:id,Pool:"coding",Node:id,State:state,Ready:true,Models:[]string{"model"},ObservedAt:now,Metrics:engines.Metrics{Running:&zero,Waiting:&zero}}}
	}
	a,b:=makeReplica("a","active"),makeReplica("b","drained")
	f:=&Fleet{replicas:[]*replica{a,b},cordoned:map[string]bool{}}
	p:=ScalingPlan{MinReplicas:1,MaxReplicas:2,HighPercent:80,LowPercent:30,CooldownSeconds:30,WindowMinutes:5}
	_,status,err:=f.ScalingAction("coding","start",ScalingRequest{Draft:ScalingDraft{Plan:&p,Acknowledge:true},Origins:map[string]string{"a":a.origin.String(),"b":b.origin.String()}})
	if err!=nil || status!=200 {t.Fatalf("start: %d %v",status,err)}
	run:=f.scaling["coding"]
	run.lastAction=now.Add(-time.Minute)
	a.view.InFlight=4
	f.reconcileScaling(now)
	f.reconcileScaling(now)
	f.reconcileScaling(now)
	if b.view.State!="drained" {t.Fatal("reused stale sample")}
	for i:=1;i<=2;i++ {
		at:=now.Add(time.Duration(i)*time.Second)
		a.view.ObservedAt=at
  f.reconcileScaling(at)
  if b.view.State!="drained" {t.Fatal("counted incomplete observation round")}
  b.view.ObservedAt=at
  f.reconcileScaling(at)
	}
	if b.view.State!="active" || len(run.Events)!=1 {t.Fatal("standby not resumed")}
	a.view.InFlight=0
	b.view.InFlight=1
	run.lastAction=now.Add(-time.Minute)
	for i:=3;i<=5;i++ {
		at:=now.Add(time.Duration(i)*time.Second)
		a.view.ObservedAt,b.view.ObservedAt=at,at
		f.reconcileScaling(at)
	}
	if b.view.State!="active" {t.Fatal("drained busy standby")}
	b.view.InFlight=0
	at:=now.Add(6*time.Second)
	a.view.ObservedAt,b.view.ObservedAt=at,at
	f.reconcileScaling(at)
	if a.view.State!="active" || b.view.State!="drained" || len(run.Events)!=2 {t.Fatal("safe scale-in failed")}
	f.reconcileScaling(at.Add(time.Minute))
	if run.State!="suspended" {t.Fatal("stale metrics did not suspend")}
}

func TestScalingRejectsInvalidOriginAndPreservesReadyCapacity(t *testing.T) {
 now:=time.Now().UTC()
 zero, high:=float64(0),float64(.95)
 makeReplica:=func(id,state string)*replica {
  u,err:=Origin("http://"+id+":8000");if err!=nil {t.Fatal(err)}
  return &replica{origin:u,spec:ReplicaConfig{ID:id,MaxInFlight:4},view:ReplicaView{ID:id,Pool:"coding",Node:id,State:state,Ready:true,Models:[]string{"model"},ObservedAt:now,Metrics:engines.Metrics{Running:&zero,Waiting:&zero,KVCache:&zero}}}
 }
 a,b:=makeReplica("a","active"),makeReplica("b","drained")
 f:=&Fleet{replicas:[]*replica{a,b},cordoned:map[string]bool{},policies:map[string]RoutingPolicy{"coding":{Strategy:WeightedRouting,MaxKVRatio:.9}}}
 p:=ScalingPlan{MinReplicas:1,MaxReplicas:2,HighPercent:80,LowPercent:30,CooldownSeconds:30,WindowMinutes:5}
 req:=ScalingRequest{Draft:ScalingDraft{Plan:&p,Acknowledge:true},Origins:map[string]string{"a":a.origin.String(),"b":"http://changed:8000"}}
 if _,status,_:=f.ScalingAction("coding","start",req);status!=409 {t.Fatal("accepted stale origin")}
 req.Origins["b"]=b.origin.String()
 _,status,err:=f.ScalingAction("coding","start",req);if status!=200 || err!=nil {t.Fatal(status,err)}
 run:=f.scaling["coding"];run.lastAction=now.Add(-time.Minute)
 a.view.InFlight=4
 for i:=1;i<=3;i++ {at:=now.Add(time.Duration(i)*time.Second);a.view.ObservedAt,b.view.ObservedAt=at,at;f.reconcileScaling(at)}
 if b.view.State!="active" {t.Fatal("standby not resumed")}
 a.view.InFlight=0;a.view.Metrics.KVCache=&high
 run.lastAction=now.Add(-time.Minute)
 for i:=4;i<=6;i++ {at:=now.Add(time.Duration(i)*time.Second);a.view.ObservedAt,b.view.ObservedAt=at,at;f.reconcileScaling(at)}
 if b.view.State!="active" {t.Fatal("drained last policy-ready replica")}
 if _,status,_:=f.ScalingAction("coding","stop",ScalingRequest{Draft:ScalingDraft{Acknowledge:true,RunID:run.ID}});status!=200 {t.Fatal("stop failed")}
 if b.view.State!="active" {t.Fatal("stop changed membership")}
}
