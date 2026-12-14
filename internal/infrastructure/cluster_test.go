package infrastructure

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWeightedCapacityAndNodeMaintenance(t *testing.T) {
	engine := func(w http.ResponseWriter, r *http.Request) {}
	metrics := func() string { return "vllm:num_requests_running 0\nvllm:num_requests_waiting 0\n" }
	a := testEngine(t, "model", engine, metrics)
	b := testEngine(t, "model", engine, metrics)
	f := testFleet(t, a.URL, b.URL)
	f.cluster = &ClusterConfig{}
	f.nodes[0].Cluster = "spark"
	f.replicas[0].spec.Weight = 1
	f.replicas[0].spec.MaxInFlight = 1
	f.replicas[1].spec.Weight = 3
	f.replicas[1].spec.MaxInFlight = 2
	action(t, f, "r0", "resume", 200)
	action(t, f, "r1", "resume", 200)
	r0 := f.admit("pool", "model")
	r1 := f.admit("pool", "model")
	r2 := f.admit("pool", "model")
	if r0 != f.replicas[0] || r1 != f.replicas[1] || r2 != f.replicas[1] || f.admit("pool", "model") != nil {
		t.Fatal("capacity limits or weighted selection failed")
	}
	if code, _ := f.NodeAction("r0", "cordon"); code != 409 { t.Fatal("saturated alternate must block cordon") }
	f.release(r2)
	if code, err := f.NodeAction("r0", "cordon"); code != 200 { t.Fatalf("cordon: %d %v",code,err) }
	v := f.Topology().Nodes[0]
	if v.State != "draining" || v.InFlight != 1 || v.Cluster != "spark" || v.IdleObserved { t.Fatalf("unexpected topology: %+v",v) }
	action(t, f, "r0", "resume", 409)
	action(t, f, "r0", "start", 409)
	if code, _ := f.NodeAction("r0", "uncordon"); code != 409 { t.Fatal("uncordon before drain") }
	r3:=f.admit("pool","model")
	if r3 != f.replicas[1] { t.Fatal("cordoned node admitted") }
	f.release(r3)
	f.release(r0)
	if f.Topology().Nodes[0].IdleObserved { t.Fatal("pre-drain idle observation cannot be reused") }
	f.poll(f.ctx, f.replicas[0])
	if v := f.Topology().Nodes[0]; v.State!="drained" || !v.IdleObserved { t.Fatalf("fresh drained idle: %+v",v) }
	if code,_ := f.NodeAction("r1","cordon"); code != 409 { t.Fatal("must not cordon last active node") }
	if code,_ := f.NodeAction("r0","uncordon"); code != 200 { t.Fatal("uncordon") }
	if f.Views()[0].State!="drained" { t.Fatal("uncordon implicitly resumed replica") }
	f.release(r1)
}

func TestCordonModelCoverageAndAuthorization(t *testing.T) {
	a:=testEngine(t,"a",func(http.ResponseWriter,*http.Request){},nil)
	b:=testEngine(t,"b",func(http.ResponseWriter,*http.Request){},nil)
	f:=testFleet(t,a.URL,b.URL)
	action(t,f,"r0","resume",200)
	action(t,f,"r1","resume",200)
	if code,_:=f.NodeAction("r0","cordon"); code!=409 { t.Fatal("disabled") }
	f.cluster=&ClusterConfig{}
	if code,_:=f.NodeAction("r0","cordon"); code!=409 { t.Fatal("different model must not satisfy redundancy") }
	f.replicas[1].view.Models=[]string{"a"}
	f.replicas[1].view.ObservedAt=time.Now().Add(-time.Minute)
	if code,_:=f.NodeAction("r0","cordon"); code!=409 { t.Fatal("stale alternate") }
	f.replicas[1].view.ObservedAt=time.Now()
	f.cluster.MinReadyReplicas=2
	if code,_:=f.NodeAction("r0","cordon"); code!=409 { t.Fatal("minimum ready not enforced") }
	f.cluster.MinReadyReplicas=1
	management,routing:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(New(Config{}),f,management,routing)
	for _, tc:=range []struct{ method,path,token string; code int }{
		{"GET","/topology",routing,401},
		{"POST","/nodes/r0/cordon",routing,401},
		{"GET","/topology",management,200},
		{"POST","/nodes/r0/cordon",management,200},
		{"POST","/nodes/r0/anything",management,400},
	} {
		req:=httptest.NewRequest(tc.method,tc.path,nil); req.Header.Set("Authorization","Bearer "+tc.token)
		w:=httptest.NewRecorder(); h.ServeHTTP(w,req)
		if w.Code!=tc.code { t.Fatalf("%s: %d want %d",tc.path,w.Code,tc.code) }
	}
}

func TestDiagnosticsParserAndCapacityConfig(t *testing.T) {
	s:=ParseSample(Node{}, "DIAGNOSTICS\nkernel 6.17.0-nvidia\ndriver 580.0\nnet enp1s0 up 10000\nnet eth1 down -1\nnet invalid broken 12\nrdma mlx5_0\n",time.Now())
	d:=s.Diagnostics
	if d==nil || len(d.Interfaces)!=2 || d.Interfaces[0].SpeedMbps==nil || *d.Interfaces[0].SpeedMbps!=10000 || d.Interfaces[1].SpeedMbps!=nil || len(d.RDMA)!=1 || d.Driver!="580.0" { t.Fatalf("diagnostics: %+v",d) }
	if validateCluster(Config{Nodes: []Node{{ID:"n",Cluster:"invalid group"}}})==nil { t.Fatal("invalid cluster accepted") }
	if validateCluster(Config{ClusterManagement:&ClusterConfig{MinReadyReplicas:-1}})==nil { t.Fatal("invalid minimum accepted") }
	c:=Config{Nodes:[]Node{{ID:"n",EngineURL:"http://127.0.0.1:8000"}},Replicas:[]ReplicaConfig{{ID:"r",Node:"n",Pool:"p",Weight:101}}}
	if validateReplicas(c)==nil { t.Fatal("invalid weight accepted") }
	c.Replicas[0].Weight=1
	c.Replicas[0].MaxInFlight=-1
	if validateReplicas(c)==nil { t.Fatal("invalid capacity accepted") }
}
