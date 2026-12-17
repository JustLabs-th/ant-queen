package infrastructure

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func keyFixture(b byte) string {
	wire:=make([]byte,51)
	binary.BigEndian.PutUint32(wire[:4],11)
	copy(wire[4:15],"ssh-ed25519")
	binary.BigEndian.PutUint32(wire[15:19],32)
	for i:=19;i<len(wire);i++ {wire[i]=b}
	return base64.StdEncoding.EncodeToString(wire)
}

func registryFixture(t *testing.T) (*NodeRegistry,Config,NodeDraft,*atomic.Int32) {
	t.Helper()
	dir:=t.TempDir()
	if err:=os.Chmod(dir,0700);err!=nil {t.Fatal(err)}
	cfg:=Config{NodeRegistryPath:filepath.Join(dir,"nodes.json"),NodeRegistryCIDRs:[]string{"192.0.2.0/24"},
		Nodes:[]Node{{ID:"static",Host:"192.0.2.9",Kind:"nvidia",User:"monitor"}}}
	r,err:=NewNodeRegistry(cfg)
	if err!=nil {t.Fatal(err)}
	key:=keyFixture(7)
	var probes atomic.Int32
	r.scan=func(context.Context,NodeDraft)(string,error){return key,nil}
	r.probe=func(_ context.Context,n storedNode)(Sample,error){
		probes.Add(1)
		return Sample{ID:n.ID,Kind:"gb10",Status:"online",ObservedAt:time.Now().UTC(),GPUs:[]GPU{{Name:"NVIDIA GB10"}}},nil
	}
	d:=NodeDraft{ID:"gpu",Host:"192.0.2.10",Port:2222,User:"monitor",Kind:"auto",Cluster:"lab"}
	return r,cfg,d,&probes
}

func TestRegistryConfirmThenSaveReloadAndDelete(t *testing.T) {
	r,cfg,d,probes:=registryFixture(t)
	ctx:=context.Background()
	view,err:=r.Test(ctx,d)
	if err!=nil || view.Verified || view.Fingerprint=="" || probes.Load()!=0 {t.Fatalf("discovery must not authenticate: %+v %v",view,err)}
	if _,err:=r.Save(ctx,d);err==nil {t.Fatal("save accepted without fingerprint")}
	d.Fingerprint,_=hostFingerprint(keyFixture(8))
	if _,err:=r.Test(ctx,d);err==nil || probes.Load()!=0 {t.Fatal("mismatched fingerprint authenticated")}
	d.Fingerprint=view.Fingerprint
	out,err:=r.Test(ctx,d)
	if err!=nil || !out.Verified || out.Kind!="gb10" || probes.Load()!=1 {t.Fatalf("test: %+v %v",out,err)}
	saved,err:=r.Save(ctx,d)
	if err!=nil || saved.Kind!="gb10" || !validRevision(saved.Revision) || probes.Load()!=2 {t.Fatalf("save %+v %v",saved,err)}
	if info,err:=os.Stat(cfg.NodeRegistryPath);err!=nil || info.Mode().Perm()!=0600 {t.Fatal("file not private")}
	loaded,err:=NewNodeRegistry(cfg)
	if err!=nil || len(loaded.View().Nodes)!=2 || loaded.View().Nodes[0].Fingerprint!=d.Fingerprint {t.Fatalf("reload: %v",err)}
	c:=New(cfg); c.Registry=r
	if nodes:=c.Snapshot().Nodes;len(nodes)!=2 || nodes[1].Status!="online" {t.Fatalf("live snapshot %+v",nodes)}
	if _,err:=r.Save(ctx,d);err==nil {t.Fatal("duplicate/stale creation accepted")}
	d.Revision=saved.Revision
	d.Cluster="updated"
	next,err:=r.Save(ctx,d)
	if err!=nil || next.Revision==saved.Revision {t.Fatalf("update: %+v %v",next,err)}
	if err:=r.Delete(d.ID,saved.Revision);err==nil {t.Fatal("stale delete accepted")}
	if err:=r.Delete("static",next.Revision);err==nil {t.Fatal("operator node deleted")}
	if err:=r.Delete(d.ID,next.Revision);err!=nil {t.Fatal(err)}
	if len(c.Snapshot().Nodes)!=1 {t.Fatal("deleted node remains")}
	reloaded,err:=NewNodeRegistry(cfg)
	if err!=nil || len(reloaded.View().Nodes)!=1 {t.Fatalf("delete did not persist: %v",err)}
}

func TestRegistryInvalidTargetsAndNoMutationOnFailure(t *testing.T) {
	r,cfg,d,probes:=registryFixture(t)
	ctx:=context.Background()
	for _,host:=range []string{"example.com","127.0.0.1","169.254.169.254","192.0.3.1","::ffff:192.0.2.10","-oProxyCommand=x","192.0.2.010"} {
		x:=d;x.Host=host
		if _,err:=r.Test(ctx,x);err==nil {t.Fatalf("accepted %q",host)}
	}
	d.Fingerprint,_=hostFingerprint(keyFixture(7))
	x:=d;x.User="-root"
	if _,err:=r.Test(ctx,x);err==nil {t.Fatal("invalid username")}
	x=d;x.ID="static"
	if _,err:=r.Save(ctx,x);err==nil {t.Fatal("config override accepted")}
	if probes.Load()!=0 {t.Fatal("invalid target reached probe")}
	// Replace the persistence destination with a directory to force rename failure.
	if err:=os.Mkdir(cfg.NodeRegistryPath,0700);err!=nil {t.Fatal(err)}
	if _,err:=r.Save(ctx,d);err==nil || len(r.Samples())!=0 {t.Fatal("failed disk write mutated state")}
	if _,err:=NewNodeRegistry(cfg);err==nil {t.Fatal("invalid persistence path accepted")}
}

func TestRegistryHostKeyAndHardwareDetection(t *testing.T) {
	for _,key:=range []string{"", "garbage", strings.Repeat("A",100)} {
		if _,err:=hostFingerprint(key);err==nil {t.Fatal("bad key accepted")}
	}
	output:="CPU_START\ncpu 100 0 50 850 0 0 0 0\nCPU_END\ncpu 120 0 60 920 0 0 0 0\nMEMORY\nMemTotal: 1048576 kB\nMemAvailable: 524288 kB\nGPU\nNVIDIA GB10, 42, 55, 100.5, 32768, 16384\n"
	s,err:=parseManagedSample(NodeDraft{ID:"gpu",Kind:"auto"},output,time.Now())
	if err!=nil || s.Kind!="gb10" || s.GPUs[0].MemoryUsed!=nil {t.Fatalf("bad unified memory accounting: %+v %v",s,err)}
	s,err=parseManagedSample(NodeDraft{ID:"gpu",Kind:"auto"},strings.ReplaceAll(output,"GB10","RTX 5090"),time.Now())
	if err!=nil || s.Kind!="nvidia" || s.GPUs[0].MemoryUsed==nil {t.Fatalf("bad discrete accounting: %+v %v",s,err)}
	if _,err:=parseManagedSample(NodeDraft{ID:"gpu",Kind:"nvidia"},output,time.Now());err==nil {t.Fatal("mismatched hardware accepted")}
	if _,err:=parseManagedSample(NodeDraft{ID:"gpu",Kind:"auto"},"GPU\n",time.Now());err==nil {t.Fatal("missing GPU accepted")}
	if err:=sshFailure(context.Background(),"Permission denied (publickey)").Error();!strings.Contains(err,"authentication") {t.Fatal(err)}
}

func TestRegistryManagementRoutes(t *testing.T) {
	r,cfg,d,_:=registryFixture(t)
	c:=New(cfg);c.Registry=r
	f,err:=NewFleet(context.Background(),cfg)
	if err!=nil {t.Fatal(err)}
	m,route:=strings.Repeat("m",32),strings.Repeat("r",32)
	h:=Handler(c,f,m,route)
	call:=func(method,path,token,body string,want int) *httptest.ResponseRecorder {
		t.Helper()
		req:=httptest.NewRequest(method,path,strings.NewReader(body));req.Header.Set("Authorization","Bearer "+token)
		w:=httptest.NewRecorder();h.ServeHTTP(w,req)
		if w.Code!=want {t.Fatalf("%s %s: %d want %d: %s",method,path,w.Code,want,w.Body.String())}
		return w
	}
	b,_:=json.Marshal(d)
	call("GET","/node-registry",route,"",401)
	call("POST","/node-registry/test",route,string(b),401)
	call("PUT","/node-registry/gpu",route,string(b),401)
	call("DELETE","/node-registry/gpu",route,"{}",401)
	call("POST","/node-registry/test",m,`{"id":"x","private_key":"not allowed"}`,400)
	call("POST","/node-registry/test",m,strings.Repeat(" ",8193)+"{}",400)
	w:=call("POST","/node-registry/test",m,string(b),200)
	var result NodeConnection
	if json.Unmarshal(w.Body.Bytes(),&result)!=nil || result.Verified {t.Fatal("discovery malformed")}
	d.Fingerprint=result.Fingerprint
	b,_=json.Marshal(d)
	call("PUT","/node-registry/wrong",m,string(b),400)
	w=call("PUT","/node-registry/gpu",m,string(b),200)
	var saved NodeRecord
	if json.Unmarshal(w.Body.Bytes(),&saved)!=nil || strings.Contains(w.Body.String(),"host_key") {t.Fatal("unexpected write response")}
	w=call("GET","/node-registry",m,"",200)
	if strings.Contains(w.Body.String(),"host_key") || !strings.Contains(w.Body.String(),saved.Revision) {t.Fatal("registry response leaks key or misses node")}
	w=call("GET","/topology",m,"",200)
	if !strings.Contains(w.Body.String(),`"state":"monitoring"`) {t.Fatal("new node absent from topology")}
	call("POST","/nodes/gpu/cordon",m,"",409) // config does not enable maintenance
	body,_:=json.Marshal(NodeRevision{Revision:saved.Revision})
	call("DELETE","/node-registry/gpu",m,string(body),200)
}

func TestRegistryPollDoesNotPublishDeletedNode(t *testing.T) {
	r,_,d,_:=registryFixture(t)
	d.Fingerprint,_=hostFingerprint(keyFixture(7))
	saved,err:=r.Save(context.Background(),d)
	if err!=nil {t.Fatal(err)}
	started,release:=make(chan struct{}),make(chan struct{})
	r.probe=func(ctx context.Context,n storedNode)(Sample,error){
		close(started)
		select {case <-ctx.Done(): case <-release:}
		return Sample{},errors.New("test cancelled")
	}
	ctx,cancel:=context.WithCancel(context.Background())
	defer cancel()
	done:=make(chan struct{})
	go func(){r.Run(ctx,make(chan struct{},1));close(done)}()
	select {case <-started:case <-time.After(3*time.Second):t.Fatal("poll did not start")}
	if err:=r.Delete(d.ID,saved.Revision);err!=nil {t.Fatal(err)}
	close(release)
	cancel()
	select {case <-done:case <-time.After(3*time.Second):t.Fatal("poll did not stop")}
	if len(r.Samples())!=0 {t.Fatal("deleted node was resurrected")}
}

func TestRegistryAnalyticsLineage(t *testing.T) {
	r,cfg,d,_:=registryFixture(t)
	cfg.Analytics=&AnalyticsConfig{HistoryPath:filepath.Join(filepath.Dir(cfg.NodeRegistryPath),"history.json")}
	d.Fingerprint,_=hostFingerprint(keyFixture(7))
	saved,err:=r.Save(context.Background(),d)
	if err!=nil {t.Fatal(err)}
	a,err:=NewAnalytics(cfg,r)
	if err!=nil {t.Fatal(err)}
	now:=time.Now().UTC().Add(-time.Minute)
	a.record(now,r.Samples(),nil)
	if p,ok:=a.History("node",d.ID);!ok || len(p)!=1 {t.Fatal("managed history absent")}
	a.save()
	loaded,err:=NewNodeRegistry(cfg)
	if err!=nil {t.Fatal(err)}
	b,err:=NewAnalytics(cfg,loaded)
	if err!=nil {t.Fatal(err)}
	if p,ok:=b.History("node",d.ID);!ok || len(p)!=1 {t.Fatal("managed history reload absent")}
	d.Revision=saved.Revision
	d.Host="192.0.2.12"
	next,err:=r.Save(context.Background(),d)
	if err!=nil {t.Fatal(err)}
	a.record(now.Add(time.Second),r.Samples(),nil)
	if p,ok:=a.History("node",d.ID);!ok || len(p)!=1 || !p[0].At.After(now) {t.Fatal("old revision history leaked into new node")}
	if err:=r.Delete(d.ID,next.Revision);err!=nil {t.Fatal(err)}
	a.record(now.Add(2*time.Second),r.Samples(),nil)
	if _,ok:=a.History("node",d.ID);ok {t.Fatal("removed series retained")}
}

// Healthy nodes must keep fresh samples even when every other node times out.
func TestRegistryPollRoundFitsInsideStaleWindow(t *testing.T) {
	const largestRegistry = 64
	rounds := (largestRegistry + registryProbeConcurrency - 1) / registryProbeConcurrency
	worstRound := time.Duration(rounds)*registryProbeTimeout + registryPollInterval
	if worstRound >= sampleStaleAfter {
		t.Fatalf("worst polling round %s must stay under the %s stale threshold", worstRound, sampleStaleAfter)
	}
}
