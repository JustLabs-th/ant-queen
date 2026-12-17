package infrastructure

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The registry has a dedicated pool of probe slots. At the 64-node limit,
// four batches of probes can run within the sample freshness window.
const (
	registryProbeTimeout     = 8 * time.Second
	registryPollInterval     = 5 * time.Second
	registryProbeConcurrency = 16
)

// NodeDraft contains only monitoring configuration. Credentials, executable paths,
// and engine destinations are operator-owned, never accepted from the browser.
type NodeDraft struct {
	ID          string `json:"id"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	User        string `json:"user"`
	Kind        string `json:"kind"`
	Cluster     string `json:"cluster,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Revision    string `json:"revision,omitempty"`
}

type NodeRecord struct {
	NodeDraft
	Source string `json:"source"`
}
type NodeRegistryView struct {
	Enabled bool         `json:"enabled"`
	Nodes   []NodeRecord `json:"nodes"`
}
type NodeConnection struct {
	Fingerprint string  `json:"fingerprint"`
	Verified    bool    `json:"verified"`
	Kind        string  `json:"kind,omitempty"`
	Sample      *Sample `json:"sample,omitempty"`
}
type NodeRevision struct {
	Revision string `json:"revision"`
}

type storedNode struct {
	NodeDraft
	HostKey string `json:"host_key"`
}
type monitoredNode struct {
	spec   storedNode
	sample Sample
}

type NodeRegistry struct {
	mu      sync.RWMutex
	config  Config
	allowed []netip.Prefix
	nodes   map[string]*monitoredNode
	// Limit interactive SSH probes independently of the polling pool.
	tests chan struct{}
	scan  func(context.Context, NodeDraft) (string, error)
	probe func(context.Context, storedNode) (Sample, error)
}

func registrySettings(c Config) ([]netip.Prefix, error) {
	if c.NodeRegistryPath == "" {
		if len(c.NodeRegistryCIDRs) != 0 { return nil, errors.New("node_registry_cidrs requires node_registry_path") }
		return nil, nil
	}
	if !filepath.IsAbs(c.NodeRegistryPath) || filepath.Clean(c.NodeRegistryPath) != c.NodeRegistryPath ||
		c.NodeRegistryPath == c.KnownHosts || c.NodeRegistryPath == c.SSHKey ||
		(c.Analytics != nil && c.NodeRegistryPath == c.Analytics.HistoryPath) {
		return nil, errors.New("node_registry_path must be a separate absolute file")
	}
	if len(c.NodeRegistryCIDRs) == 0 || len(c.NodeRegistryCIDRs) > 64 { return nil, errors.New("node registry requires 1–64 allowed CIDRs") }
	allowed := make([]netip.Prefix, 0, len(c.NodeRegistryCIDRs))
	for _, raw := range c.NodeRegistryCIDRs {
		p, err := netip.ParsePrefix(raw)
		if err != nil || p.Addr().Is4In6() || p.Bits() == 0 { return nil, errors.New("invalid node registry CIDR") }
		allowed = append(allowed, p.Masked())
	}
	return allowed, nil
}

// NewNodeRegistry reads a private, operator-selected file; malformed, untrusted
// or incompatible state fails startup instead of silently losing inventory.
func NewNodeRegistry(c Config) (*NodeRegistry, error) {
	allowed, err := registrySettings(c)
	if err != nil { return nil, err }
	r := &NodeRegistry{config:c, allowed:allowed, nodes:map[string]*monitoredNode{}, tests:make(chan struct{},2), scan:scanHostKey}
	r.probe = r.probeNode
	if !r.enabled() { return r,nil }
	if d, err := os.Stat(filepath.Dir(c.NodeRegistryPath)); err != nil || !d.IsDir() || d.Mode().Perm()&0077 != 0 {
		return nil, errors.New("node registry directory must exist and be private (0700)")
	}
	info, err := os.Lstat(c.NodeRegistryPath)
	if errors.Is(err,os.ErrNotExist) { return r,nil }
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 { return nil,errors.New("node registry must be a private regular file") }
	f,err := os.Open(c.NodeRegistryPath)
	if err != nil { return nil,err }
	defer f.Close()
	body,err:=io.ReadAll(io.LimitReader(f,1<<20+1))
	if err!=nil || len(body)>1<<20 { return nil,errors.New("cannot read node registry or file exceeds limit") }
	var records []storedNode
	if err:=DecodeNodeJSON(strings.NewReader(string(body)), &records); err!=nil || records==nil { return nil,errors.New("invalid node registry file") }
	if len(records)+len(c.Nodes)>64 { return nil,errors.New("node registry exceeds 64 total nodes") }
	for _, n:=range records {
		d:=n.NodeDraft
		if err:=r.validate(d); err!=nil || (d.Kind!="gb10" && d.Kind!="nvidia") || !validRevision(d.Revision) {
			return nil,errors.New("invalid stored node")
		}
		fp,err:=hostFingerprint(n.HostKey)
		if err!=nil || fp!=d.Fingerprint { return nil,errors.New("invalid stored SSH host key") }
		if r.conflict(d, false) != nil { return nil,errors.New("duplicate node ID or address in registry") }
		r.nodes[d.ID]=&monitoredNode{spec:n,sample:pendingNode(d)}
	}
	return r,nil
}

func (r *NodeRegistry) enabled() bool { return r!=nil && r.config.NodeRegistryPath!="" }
func pendingNode(d NodeDraft) Sample { return Sample{ID:d.ID, Kind:d.Kind, Status:"pending", GPUs:[]GPU{}} }

func validRevision(s string) bool {
	b,err:=hex.DecodeString(s)
	return err==nil && len(b)==16
}

// Validate also runs before loading and every interactive operation. Literal IPs
// plus an operator CIDR allowlist prevent DNS rebinding and arbitrary URL probes.
func (r *NodeRegistry) validate(d NodeDraft) error {
	if !nodeID.MatchString(d.ID) || !sshUser.MatchString(d.User) || (d.Cluster!="" && !nodeID.MatchString(d.Cluster)) {
		return errors.New("invalid node ID, SSH user or cluster")
	}
	if d.Port<1 || d.Port>65535 { return errors.New("SSH port must be 1–65535") }
	if d.Kind!="auto" && d.Kind!="gb10" && d.Kind!="nvidia" { return errors.New("unknown hardware type") }
	if d.Revision!="" && !validRevision(d.Revision) { return errors.New("invalid revision") }
	if d.Fingerprint!="" {
		b,err:=base64.RawStdEncoding.DecodeString(strings.TrimPrefix(d.Fingerprint,"SHA256:"))
		if err!=nil || len(b)!=32 || !strings.HasPrefix(d.Fingerprint,"SHA256:") || d.Fingerprint!="SHA256:"+base64.RawStdEncoding.EncodeToString(b) {
			return errors.New("invalid SSH SHA256 fingerprint")
		}
	}
	ip,err:=netip.ParseAddr(d.Host)
	if err!=nil || ip.Zone()!="" || ip.Is4In6() || ip.String()!=d.Host || !ip.IsGlobalUnicast() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return errors.New("use a canonical unicast IP address (no hostname, loopback or link-local)")
	}
	for _,p:=range r.allowed { if p.Contains(ip) { return nil } }
	return errors.New("node IP is outside the operator allowlist")
}

func hostFingerprint(key string) (string,error) {
	raw,err:=base64.StdEncoding.DecodeString(key)
	// OpenSSH wire format: string "ssh-ed25519", string 32-byte public key.
	if err!=nil || len(raw)!=51 || binary.BigEndian.Uint32(raw[:4])!=11 || string(raw[4:15])!="ssh-ed25519" ||
		binary.BigEndian.Uint32(raw[15:19])!=32 || key!=base64.StdEncoding.EncodeToString(raw) {
		return "",errors.New("invalid Ed25519 host key")
	}
	h:=sha256.Sum256(raw)
	return "SHA256:"+base64.RawStdEncoding.EncodeToString(h[:]),nil
}

func scanHostKey(ctx context.Context,d NodeDraft) (string,error) {
	ctx,cancel:=context.WithTimeout(ctx,5*time.Second); defer cancel()
	cmd:=exec.CommandContext(ctx,"ssh-keyscan","-T","3","-p",strconv.Itoa(d.Port),"-t","ed25519",d.Host)
	var out boundOutput
	cmd.Stdout=&out
	if err:=cmd.Run(); err!=nil { return "",errors.New("SSH host key discovery failed; check IP, port, firewall and Ed25519 support") }
	key:=""
	for _,line:=range strings.Split(out.String(),"\n") {
		fields:=strings.Fields(line)
		if len(fields)!=3 || fields[1]!="ssh-ed25519" { continue }
		if _,err:=hostFingerprint(fields[2]); err!=nil { return "",err }
		if key!="" && key!=fields[2] { return "",errors.New("multiple different SSH host keys") }
		key=fields[2]
	}
	if key=="" { return "",errors.New("no Ed25519 SSH host key found") }
	return key,nil
}

func (r *NodeRegistry) probeNode(ctx context.Context,n storedNode) (Sample,error) {
	d:=n.NodeDraft
	ctx,cancel:=context.WithTimeout(ctx,registryProbeTimeout); defer cancel()
	// Use a per-connection pin, not TOFU or mutation of shared known_hosts.
	f,err:=os.CreateTemp("",".queen-known-host-*")
	if err!=nil { return Sample{},errors.New("cannot prepare SSH host pin") }
	defer os.Remove(f.Name())
	host:=d.Host
	if d.Port!=22 { host=net.JoinHostPort(host,strconv.Itoa(d.Port)); if !strings.HasPrefix(host,"[") { host="["+d.Host+"]:"+strconv.Itoa(d.Port) } }
	_,err=fmt.Fprintf(f,"%s ssh-ed25519 %s\n",host,n.HostKey)
	closeErr:=f.Close()
	if err!=nil || closeErr!=nil { return Sample{},errors.New("cannot prepare SSH host pin") }
	script:=sampleScript
	if r.config.ClusterManagement!=nil && r.config.ClusterManagement.Diagnostics { script+=diagnosticsScript }
	cmd:=exec.CommandContext(ctx,"ssh","-F","/dev/null","-o","BatchMode=yes","-o","StrictHostKeyChecking=yes",
		"-o","IdentitiesOnly=yes","-o","UserKnownHostsFile="+f.Name(),"-o","GlobalKnownHostsFile=/dev/null",
		"-o","HostKeyAlgorithms=ssh-ed25519","-o","ConnectTimeout=4","-o","ForwardAgent=no","-o","ClearAllForwardings=yes",
		"-p",strconv.Itoa(d.Port),"-i",r.config.SSHKey,"-l",d.User,"--",d.Host,script)
	var out,stderr boundOutput
	cmd.Stdout,cmd.Stderr=&out,&stderr
	if err:=cmd.Run();err!=nil { return Sample{},sshFailure(ctx,stderr.String()) }
	return parseManagedSample(d, out.String(), time.Now().UTC())
}

func parseManagedSample(d NodeDraft, output string, at time.Time) (Sample,error) {
	// Determine the memory accounting mode based on the observed NVIDIA GPU names.
	s:=ParseSample(Node{ID:d.ID,Kind:"nvidia"},output,at)
	kind:="nvidia"
	gb10:=0
	for _,g:=range s.GPUs { if strings.Contains(strings.ToLower(g.Name),"gb10") { gb10++ } }
	if gb10>0 { kind="gb10" }
	if len(s.GPUs)==0 { return Sample{},errors.New("SSH connected, but no NVIDIA GPUs were detected; check nvidia-smi") }
	if gb10>0 && gb10!=len(s.GPUs) { return Sample{},errors.New("mixed unified and discrete GPUs are not supported") }
	if d.Kind!="auto" && d.Kind!=kind { return Sample{},errors.New("detected hardware does not match selected hardware type") }
	if s.Status!="online" { return Sample{},errors.New("SSH connected, but CPU or memory readings are unavailable") }
	if kind=="gb10" { s=ParseSample(Node{ID:d.ID,Kind:kind},output,s.ObservedAt) }
	return s,nil
}

func sshFailure(ctx context.Context,stderr string) error {
	switch {
	case ctx.Err()!=nil: return errors.New("SSH connection or telemetry timed out")
	case strings.Contains(stderr,"Host key verification failed") || strings.Contains(stderr,"REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return errors.New("SSH host fingerprint mismatch; verify the host before reconnecting")
	case strings.Contains(stderr,"Permission denied"): return errors.New("SSH authentication failed; check user and authorized_keys")
	case strings.Contains(stderr,"Connection refused"): return errors.New("SSH connection refused; check port and sshd")
	case strings.Contains(stderr,"No route to host") || strings.Contains(stderr,"Network is unreachable"):
		return errors.New("SSH host unreachable; check network route and firewall")
	default: return errors.New("SSH telemetry failed; check SSH account permissions and monitoring prerequisites")
	}
}

// Test without a fingerprint only discovers the unauthenticated candidate key.
// It never authenticates. The operator must verify the fingerprint independently.
func (r *NodeRegistry) Test(ctx context.Context,d NodeDraft) (NodeConnection,error) {
	result,_,err:=r.test(ctx,d)
	return result,err
}
func (r *NodeRegistry) test(ctx context.Context,d NodeDraft) (NodeConnection,storedNode,error) {
	if !r.enabled() { return NodeConnection{},storedNode{},errors.New("node registry is disabled") }
	if err:=r.validate(d);err!=nil { return NodeConnection{},storedNode{},err }
	select {
	case r.tests<-struct{}{}: defer func(){<-r.tests}()
	default: return NodeConnection{},storedNode{},errors.New("connection tests busy; retry shortly")
	}
	key,err:=r.scan(ctx,d)
	if err!=nil { return NodeConnection{},storedNode{},err }
	fp,err:=hostFingerprint(key)
	if err!=nil { return NodeConnection{},storedNode{},err }
	view:=NodeConnection{Fingerprint:fp}
	if d.Fingerprint=="" { return view,storedNode{},nil }
	if d.Fingerprint!=fp { return NodeConnection{},storedNode{},errors.New("SSH fingerprint changed or does not match confirmation") }
	spec:=storedNode{NodeDraft:d,HostKey:key}
	s,err:=r.probe(ctx,spec)
	if err!=nil { return NodeConnection{},storedNode{},err }
	spec.Kind=s.Kind
	view.Verified,view.Kind,view.Sample=true,s.Kind,&s
	return view,spec,nil
}

// Caller holds r.mu. Config-owned nodes are immutable and reserve their IDs.
func (r *NodeRegistry) conflict(d NodeDraft,replace bool) error {
	for _,n:=range r.config.Nodes {
		if n.ID==d.ID || (n.Host==d.Host && d.Port==22) { return errors.New("node ID or address belongs to operator config") }
	}
	for id,n:=range r.nodes {
		if id==d.ID {
			if !replace { return errors.New("node ID already exists") }
			continue
		}
		if n.spec.Host==d.Host && n.spec.Port==d.Port { return errors.New("node address already exists") }
	}
	return nil
}
func (r *NodeRegistry) checkWrite(d NodeDraft) error {
	n:=r.nodes[d.ID]
	if (n==nil && d.Revision!="") || (n!=nil && n.spec.Revision!=d.Revision) { return errors.New("node changed; refresh before saving") }
	if err:=r.conflict(d,n!=nil);err!=nil { return err }
	if n==nil && len(r.nodes)+len(r.config.Nodes)>=64 { return errors.New("maximum 64 nodes reached") }
	return nil
}

func (r *NodeRegistry) Save(ctx context.Context,d NodeDraft) (NodeRecord,error) {
	if !r.enabled() || d.Fingerprint=="" { return NodeRecord{},errors.New("registry must be enabled and fingerprint confirmed") }
	if err:=r.validate(d);err!=nil { return NodeRecord{},err }
	r.mu.RLock()
	err:=r.checkWrite(d)
	r.mu.RUnlock()
	if err!=nil { return NodeRecord{},err }
	view,spec,err:=r.test(ctx,d)
	if err!=nil || !view.Verified { if err==nil { err=errors.New("verified connection required") }; return NodeRecord{},err }
	var nonce [16]byte
	if _,err:=rand.Read(nonce[:]);err!=nil { return NodeRecord{},errors.New("cannot allocate node revision") }
	spec.Revision=hex.EncodeToString(nonce[:])
	r.mu.Lock()
	defer r.mu.Unlock()
	if err:=ctx.Err();err!=nil { return NodeRecord{},errors.New("save cancelled") }
	if err:=r.checkWrite(d);err!=nil { return NodeRecord{},err }
	// Persist the entire proposed state first. No changes become visible on failure.
	if err:=r.persist(d.ID,&spec);err!=nil { return NodeRecord{},err }
	r.nodes[d.ID]=&monitoredNode{spec:spec,sample:*view.Sample}
	return NodeRecord{NodeDraft:spec.NodeDraft,Source:"registry"},nil
}

func (r *NodeRegistry) Delete(id,revision string) error {
	if !r.enabled() { return errors.New("node registry is disabled") }
	r.mu.Lock()
	defer r.mu.Unlock()
	n:=r.nodes[id]
	if n==nil || !validRevision(revision) || n.spec.Revision!=revision { return errors.New("node is config-owned, missing or changed; refresh") }
	if err:=r.persist(id,nil);err!=nil { return err }
	delete(r.nodes,id)
	return nil
}

func (r *NodeRegistry) persist(id string, spec *storedNode) error {
	records:=make([]storedNode,0,len(r.nodes)+1)
	for k,n:=range r.nodes { if k!=id { records=append(records,n.spec) } }
	if spec!=nil { records=append(records,*spec) }
	sort.Slice(records,func(i,j int)bool{return records[i].ID<records[j].ID})
	b,err:=json.Marshal(records)
	if err!=nil || len(b)>1<<20 { return errors.New("cannot encode node registry") }
	f,err:=os.CreateTemp(filepath.Dir(r.config.NodeRegistryPath),".queen-nodes-*")
	if err!=nil { return errors.New("cannot write node registry; check storage permissions") }
	defer os.Remove(f.Name())
	_,err=f.Write(b)
	if err==nil { err=f.Sync() }
	closeErr:=f.Close()
	if err!=nil || closeErr!=nil || os.Rename(f.Name(),r.config.NodeRegistryPath)!=nil { return errors.New("cannot persist node registry; no changes applied") }
	return nil
}

func (r *NodeRegistry) View() NodeRegistryView {
	v:=NodeRegistryView{Enabled:r.enabled(),Nodes:[]NodeRecord{}}
	if r==nil {return v}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _,n:=range r.config.Nodes {
		v.Nodes=append(v.Nodes,NodeRecord{NodeDraft:NodeDraft{ID:n.ID,Host:n.Host,Port:22,User:n.User,Kind:n.Kind,Cluster:n.Cluster},Source:"config"})
	}
	for _,n:=range r.nodes { v.Nodes=append(v.Nodes,NodeRecord{NodeDraft:n.spec.NodeDraft,Source:"registry"}) }
	sort.Slice(v.Nodes,func(i,j int)bool{return v.Nodes[i].ID<v.Nodes[j].ID})
	return v
}

func (r *NodeRegistry) Samples() []Sample {
	if r==nil {return nil}
	r.mu.RLock()
	defer r.mu.RUnlock()
	out:=make([]Sample,0,len(r.nodes))
	for _,n:=range r.nodes { s:=n.sample; s.registryRevision=n.spec.Revision; out=append(out,s) }
	sort.Slice(out,func(i,j int)bool{return out[i].ID<out[j].ID})
	return out
}

func (r *NodeRegistry) Run(ctx context.Context,limit chan struct{}) {
	if !r.enabled() {return}
	type poller struct { node *monitoredNode; cancel context.CancelFunc }
	pollers:=map[string]poller{}
	var wg sync.WaitGroup
	defer func(){for _,p:=range pollers {p.cancel()}; wg.Wait()}()
	ticker:=time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		r.mu.RLock()
		for id,p:=range pollers {
			if r.nodes[id]!=p.node { p.cancel(); delete(pollers,id) }
		}
		for id,n:=range r.nodes {
			if _,ok:=pollers[id];ok {continue}
			pctx,cancel:=context.WithCancel(ctx)
			pollers[id]=poller{node:n,cancel:cancel}
			wg.Add(1)
			go func(n *monitoredNode,pctx context.Context) {
				defer wg.Done()
				for {
					select {case <-pctx.Done():return;case limit<-struct{}{}:}
					s,err:=r.probe(pctx,n.spec)
					<-limit
					if err!=nil { s=pendingNode(n.spec.NodeDraft); s.Status="offline";s.ObservedAt=time.Now().UTC();s.Error=err.Error() }
					r.mu.Lock()
					if r.nodes[n.spec.ID]==n && pctx.Err()==nil {n.sample=s}
					r.mu.Unlock()
					select {case <-pctx.Done():return;case <-time.After(registryPollInterval):}
				}
			}(n,pctx)
		}
		r.mu.RUnlock()
		select {case <-ctx.Done():return;case <-ticker.C:}
	}
}

// Strict decoding of a single JSON value. HTTP callers impose an independent
// byte limit; disk callers read a bounded private file.
func DecodeNodeJSON(r io.Reader,out any) error {
	d:=json.NewDecoder(r)
	d.DisallowUnknownFields()
	if err:=d.Decode(out);err!=nil {return err}
	if d.Decode(new(any))!=io.EOF {return errors.New("expected one JSON value")}
	return nil
}
