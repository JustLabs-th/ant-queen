package infrastructure

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const ConfigurationMaxBody = 64 << 10
const configurationHistoryLimit = 16
const configurationFileLimit = 1 << 20

// Only live admission settings are editable. The full operator configuration,
// credentials, paths, membership and executable definitions never cross this API.
type ReplicaTuning struct {
	Weight      int `json:"weight"`
	MaxInFlight int `json:"max_in_flight"`
}

type ConfigurationSnapshot struct {
	SchemaVersion int                       `json:"schema_version"`
	Pools         map[string]RoutingPolicy  `json:"pools"`
	Replicas      map[string]ReplicaTuning  `json:"replicas"`
}

// Import is a complete replacement of the editable subset. Missing or null
// limits must not silently decode as zero (which would disable a safety gate).
func (s *ConfigurationSnapshot) UnmarshalJSON(b []byte) error {
	var wire struct {
		SchemaVersion int `json:"schema_version"`
		Pools map[string]struct {
			Strategy    *string  `json:"strategy"`
			MaxInFlight *int     `json:"max_in_flight"`
			MaxWaiting  *int     `json:"max_waiting_requests"`
			MaxKVRatio  *float64 `json:"max_kv_cache_ratio"`
		} `json:"pools"`
		Replicas map[string]struct {
			Weight      *int `json:"weight"`
			MaxInFlight *int `json:"max_in_flight"`
		} `json:"replicas"`
	}
	if err := DecodeNodeJSON(bytes.NewReader(b), &wire); err != nil || wire.SchemaVersion != 1 || wire.Pools == nil || wire.Replicas == nil {
		return errors.New("invalid configuration schema; expected complete version 1 snapshot")
	}
	if len(wire.Pools) > 64 || len(wire.Replicas) > 64 {
		return errors.New("configuration exceeds inventory bounds")
	}
	next := ConfigurationSnapshot{SchemaVersion: 1, Pools: map[string]RoutingPolicy{}, Replicas: map[string]ReplicaTuning{}}
	for id, p := range wire.Pools {
		if p.Strategy == nil || p.MaxInFlight == nil || p.MaxWaiting == nil || p.MaxKVRatio == nil {
			return errors.New("all pool policy fields are required")
		}
		next.Pools[id] = RoutingPolicy{Strategy: *p.Strategy, MaxInFlight: *p.MaxInFlight, MaxWaiting: *p.MaxWaiting, MaxKVRatio: *p.MaxKVRatio}
	}
	for id, r := range wire.Replicas {
		if r.Weight == nil || r.MaxInFlight == nil {
			return errors.New("all replica tuning fields are required")
		}
		next.Replicas[id] = ReplicaTuning{Weight: *r.Weight, MaxInFlight: *r.MaxInFlight}
	}
	if err := ValidateConfigurationSnapshot(next); err != nil {
		return err
	}
	*s = next
	return nil
}

func ValidateConfigurationSnapshot(s ConfigurationSnapshot) error {
	if s.SchemaVersion != 1 || s.Pools == nil || s.Replicas == nil || len(s.Pools) > 64 || len(s.Replicas) > 64 {
		return errors.New("invalid configuration snapshot")
	}
	for id, p := range s.Pools {
		if !nodeID.MatchString(id) || ValidateRoutingPolicy(p) != nil {
			return errors.New("invalid pool ID or routing policy")
		}
	}
	for id, r := range s.Replicas {
		if !nodeID.MatchString(id) || r.Weight < 1 || r.Weight > 100 || r.MaxInFlight < 0 || r.MaxInFlight > 10000 {
			return errors.New("invalid replica ID, weight or capacity")
		}
	}
	return nil
}

type ConfigurationVersion struct {
	Revision     string    `json:"revision"`
	CreatedAt    time.Time `json:"created_at"`
	Action       string    `json:"action"`
	RestoredFrom string    `json:"restored_from,omitempty"`
}
type configurationEntry struct {
	ConfigurationVersion
	Snapshot ConfigurationSnapshot `json:"configuration"`
}
type configurationJournal struct {
	SchemaVersion int                  `json:"schema_version"`
	Binding       string               `json:"inventory_binding"`
	Versions      []configurationEntry `json:"versions"` // newest first
}
type ConfigurationReplica struct {
	ID     string `json:"id"`
	Node   string `json:"node"`
	Pool   string `json:"pool"`
	Engine string `json:"engine"`
}
type ConfigurationView struct {
	Editable      bool                   `json:"editable"`
	Revision      string                 `json:"revision"`
	Configuration ConfigurationSnapshot  `json:"configuration"`
	Replicas      []ConfigurationReplica `json:"replicas"`
	History       []ConfigurationVersion `json:"history"`
	Blocked       string                 `json:"blocked,omitempty"`
}

type ConfigurationDraft struct {
	Revision      string                `json:"revision"`
	Configuration ConfigurationSnapshot `json:"configuration"`
}
type ConfigurationApply struct {
	ConfigurationDraft
	Review string `json:"review"`
}
type ConfigurationRollback struct {
	Revision       string `json:"revision"`
	TargetRevision string `json:"target_revision"`
	Review         string `json:"review"`
}

type ConfigurationChange struct {
	Kind   string `json:"kind"`
	ID     string `json:"id"`
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}
type ConfigurationPreview struct {
	Revision string                `json:"revision"`
	Review   string                `json:"review"`
	Changes  []ConfigurationChange `json:"changes"`
	Warnings []string              `json:"warnings"`
}

func ValidConfigurationRevision(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && s == hex.EncodeToString(b)
}

func configDigest(v any) string {
	b, _ := json.Marshal(v)
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

func newConfigurationRevision() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func validateConfigurationPath(c Config) error {
	p := c.ConfigurationManagementPath
	if p == "" { return nil }
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
		return errors.New("configuration_management_path must be a separate absolute file")
	}
	protected := []string{c.SSHKey,c.KnownHosts,c.NodeRegistryPath,c.DeploymentRegistryPath,c.RoutingPolicyPath}
	if c.Analytics!=nil { protected=append(protected,c.Analytics.HistoryPath) }
	for _, path := range protected {
		if path=="" {continue}
		abs,err:=filepath.Abs(path)
		if err!=nil || abs==p {return errors.New("configuration journal must not share another settings or credential file")}
		if resolved,err:=filepath.EvalSymlinks(abs);err==nil && resolved==p {return errors.New("configuration journal must not share another settings or credential file")}
	}
	return nil
}

func copyConfiguration(s ConfigurationSnapshot) ConfigurationSnapshot {
	out := ConfigurationSnapshot{SchemaVersion: s.SchemaVersion, Pools: make(map[string]RoutingPolicy, len(s.Pools)), Replicas: make(map[string]ReplicaTuning, len(s.Replicas))}
	for id, p := range s.Pools { out.Pools[id] = p }
	for id, r := range s.Replicas { out.Replicas[id] = r }
	return out
}

// All called under Fleet.mu (or before a new Fleet is published).
func (f *Fleet) replicaTuning(r *replica) ReplicaTuning {
	if f.configJournal != nil {
		return f.configJournal.Versions[0].Snapshot.Replicas[r.spec.ID]
	}
	return ReplicaTuning{Weight: weight(r.spec), MaxInFlight: r.spec.MaxInFlight}
}
func (f *Fleet) configurationSnapshotLocked() ConfigurationSnapshot {
	s := ConfigurationSnapshot{SchemaVersion: 1, Pools: map[string]RoutingPolicy{}, Replicas: map[string]ReplicaTuning{}}
	for id, p := range f.policies { s.Pools[id] = p }
	for _, r := range f.replicas { s.Replicas[r.spec.ID] = f.replicaTuning(r) }
	return s
}
func (f *Fleet) configurationInventoryValid(s ConfigurationSnapshot) bool {
	if ValidateConfigurationSnapshot(s) != nil || len(s.Pools) != len(f.policies) || len(s.Replicas) != len(f.replicas) {
		return false
	}
	for id := range f.policies {
		if _, ok := s.Pools[id]; !ok { return false }
	}
	for _, r := range f.replicas {
		if _, ok := s.Replicas[r.spec.ID]; !ok { return false }
	}
	return true
}

func readConfigurationFile(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil { return nil, err }
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("configuration journal must be a private regular file")
	}
	file, err := os.Open(path)
	if err != nil { return nil, err }
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, configurationFileLimit+1))
	if err != nil || len(b) > configurationFileLimit {
		return nil, errors.New("configuration journal exceeds bounds or cannot be read")
	}
	return b, nil
}

// Both history and current effective settings are in one atomic rename. No
// separate writes of the legacy routing registry are made after opt-in.
func writeConfigurationFile(path string, journal configurationJournal) ([32]byte, error) {
	dirInfo,err:=os.Lstat(filepath.Dir(path))
	if err!=nil || !dirInfo.IsDir() || dirInfo.Mode().Perm()&0077!=0 {return [32]byte{},errors.New("configuration journal directory must be private")}
	b, err := json.Marshal(journal)
	if err != nil || len(b) > configurationFileLimit { return [32]byte{}, errors.New("configuration journal too large") }
	file, err := os.CreateTemp(filepath.Dir(path), ".queen-config-*")
	if err != nil { return [32]byte{}, err }
	defer os.Remove(file.Name())
	_, err = file.Write(b)
	if err == nil { err = file.Sync() }
	closeErr := file.Close()
	if err != nil || closeErr != nil { return [32]byte{}, errors.New("configuration journal write failed") }
	if err := os.Rename(file.Name(), path); err != nil { return [32]byte{}, err }
	// A rename has already committed. Directory sync is best effort; do not
	// report a failed mutation after publishing the durable-file replacement.
	if dir, err := os.Open(filepath.Dir(path)); err == nil { _ = dir.Sync(); _ = dir.Close() }
	return sha256.Sum256(b), nil
}

func (f *Fleet) publishConfiguration(journal *configurationJournal, hash [32]byte) {
	f.configJournal, f.configFileHash = journal, hash
	s := journal.Versions[0].Snapshot
	f.policies = copyConfiguration(s).Pools
	for _, r := range f.replicas {
		t := s.Replicas[r.spec.ID]
		r.view.Weight, r.view.MaxInFlight = t.Weight, t.MaxInFlight
	}
}

func (f *Fleet) initConfiguration(c Config) error {
	if f.configurationPath == "" { return nil }
	dir, err := os.Lstat(filepath.Dir(f.configurationPath))
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return errors.New("configuration journal directory must exist and be private (0700)")
	}
	definitions := map[string]string{}
	defaults := map[string]RoutingPolicy{}
	for _, r := range f.replicas {
		definitions[r.spec.ID] = r.definition
		p, ok := c.RoutingPolicies[r.spec.Pool]
		if !ok { p = DefaultRoutingPolicy() }
		defaults[r.spec.Pool] = p
	}
	binding := configDigest(struct {
		Definitions map[string]string
		Defaults map[string]RoutingPolicy
	}{definitions, defaults})
	b, err := readConfigurationFile(f.configurationPath)
	if errors.Is(err, os.ErrNotExist) {
		rev, err := newConfigurationRevision()
		if err != nil { return err }
		j := configurationJournal{SchemaVersion:1, Binding:binding, Versions:[]configurationEntry{
			{ConfigurationVersion:ConfigurationVersion{Revision:rev, CreatedAt:time.Now().UTC(), Action:"baseline"}, Snapshot:f.configurationSnapshotLocked()},
		}}
		hash, err := writeConfigurationFile(f.configurationPath, j)
		if err != nil { return errors.New("cannot initialize configuration journal") }
		f.publishConfiguration(&j,hash)
		return nil
	}
	var j configurationJournal
	if err != nil || DecodeNodeJSON(bytes.NewReader(b), &j) != nil || j.SchemaVersion != 1 || j.Binding != binding || len(j.Versions) == 0 || len(j.Versions) > configurationHistoryLimit {
		return errors.New("invalid configuration journal or operator inventory changed; reconcile offline")
	}
	seen := map[string]bool{}
	for _, entry := range j.Versions {
		v := entry.ConfigurationVersion
		if !ValidConfigurationRevision(v.Revision) || seen[v.Revision] || v.CreatedAt.IsZero() ||
			(v.Action != "baseline" && v.Action != "apply" && v.Action != "routing_update" && v.Action != "rollback") ||
			(v.Action == "rollback" && !ValidConfigurationRevision(v.RestoredFrom)) ||
			(v.Action != "rollback" && v.RestoredFrom != "") || !f.configurationInventoryValid(entry.Snapshot) {
			return errors.New("invalid configuration version")
		}
		seen[v.Revision] = true
	}
	f.publishConfiguration(&j,sha256.Sum256(b))
	return nil
}

func (f *Fleet) configurationBlockedLocked() string {
	if f.maintenanceLocked() { return "maintenance step owns Fleet lifecycle" }
	for _, r := range f.replicas {
		if r.view.Benchmarking { return "benchmark running; finish it before changing admission settings" }
	}
	return ""
}
func (f *Fleet) ConfigurationView() ConfigurationView {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := ConfigurationView{Editable:f.configJournal != nil, Configuration:f.configurationSnapshotLocked(), Replicas:[]ConfigurationReplica{}, History:[]ConfigurationVersion{}, Blocked:f.configurationBlockedLocked()}
	for _, r := range f.replicas {
		v.Replicas = append(v.Replicas, ConfigurationReplica{ID:r.spec.ID, Node:r.spec.Node, Pool:r.spec.Pool, Engine:r.view.Engine})
	}
	sort.Slice(v.Replicas, func(i,j int) bool {return v.Replicas[i].ID < v.Replicas[j].ID})
	if f.configJournal != nil {
		v.Revision = f.configJournal.Versions[0].Revision
		for _, item := range f.configJournal.Versions { v.History = append(v.History,item.ConfigurationVersion) }
	}
	return v
}
func (f *Fleet) ConfigurationVersion(revision string) (ConfigurationSnapshot, bool) {
	f.mu.Lock(); defer f.mu.Unlock()
	return f.configurationVersionLocked(revision)
}
func (f *Fleet) configurationVersionLocked(revision string) (ConfigurationSnapshot, bool) {
	if f.configJournal != nil {
		for _, item := range f.configJournal.Versions {
			if item.Revision == revision { return copyConfiguration(item.Snapshot), true }
		}
	}
	return ConfigurationSnapshot{}, false
}

func configurationDiff(old, next ConfigurationSnapshot) []ConfigurationChange {
	changes := []ConfigurationChange{}
	add := func(kind,id,field string,a,b any) {
		if a != b { changes = append(changes,ConfigurationChange{Kind:kind, ID:id, Field:field, Before:fmt.Sprint(a), After:fmt.Sprint(b)}) }
	}
	pools := make([]string,0,len(next.Pools))
	for id := range next.Pools { pools=append(pools,id) }
	sort.Strings(pools)
	for _, id := range pools {
		a,b := old.Pools[id],next.Pools[id]
		add("pool",id,"strategy",a.Strategy,b.Strategy)
		add("pool",id,"max_in_flight",a.MaxInFlight,b.MaxInFlight)
		add("pool",id,"max_waiting_requests",a.MaxWaiting,b.MaxWaiting)
		add("pool",id,"max_kv_cache_ratio",a.MaxKVRatio,b.MaxKVRatio)
	}
	replicas := make([]string,0,len(next.Replicas))
	for id := range next.Replicas { replicas=append(replicas,id) }
	sort.Strings(replicas)
	for _, id := range replicas {
		a,b := old.Replicas[id],next.Replicas[id]
		add("replica",id,"weight",a.Weight,b.Weight)
		add("replica",id,"max_in_flight",a.MaxInFlight,b.MaxInFlight)
	}
	return changes
}

func (f *Fleet) previewConfigurationLocked(d ConfigurationDraft) (ConfigurationPreview,int,error) {
	if f.configJournal == nil { return ConfigurationPreview{},409,errors.New("configuration management disabled; configure configuration_management_path") }
	if d.Revision != f.configJournal.Versions[0].Revision { return ConfigurationPreview{},409,errors.New("configuration changed; reload before reviewing") }
	if !f.configurationInventoryValid(d.Configuration) { return ConfigurationPreview{},400,errors.New("invalid configuration or unknown/missing pool or replica") }
	old := f.configurationSnapshotLocked()
	p := ConfigurationPreview{Revision:d.Revision, Review:configDigest(d), Changes:configurationDiff(old,d.Configuration), Warnings:[]string{}}
	if len(p.Changes)>0 {
		p.Warnings=append(p.Warnings,"Changes affect future admissions only; active requests are not cancelled.","Zero disables the corresponding limit; enabled queue/KV gates require fresh observed gauges.")
		for _, change:=range p.Changes {
			if change.Field!="max_in_flight" {continue}
			var limit,inFlight int
			if change.Kind=="pool" {
				limit,inFlight=d.Configuration.Pools[change.ID].MaxInFlight,f.poolInFlight(change.ID)
			} else {
				limit=d.Configuration.Replicas[change.ID].MaxInFlight
				for _,r:=range f.replicas {if r.spec.ID==change.ID {inFlight=r.view.InFlight;break}}
			}
			if limit>0 && inFlight>=limit {p.Warnings=append(p.Warnings,fmt.Sprintf("%s %s currently has %d in flight; new admissions are blocked until below %d.",change.Kind,change.ID,inFlight,limit))}
		}
	}
	return p,200,nil
}
func (f *Fleet) PreviewConfiguration(d ConfigurationDraft) (ConfigurationPreview,int,error) {
	f.mu.Lock();defer f.mu.Unlock()
	return f.previewConfigurationLocked(d)
}

func (f *Fleet) saveConfigurationLocked(s ConfigurationSnapshot, action, restored string) (int,error) {
	if blocked:=f.configurationBlockedLocked(); blocked!="" { return 409,errors.New(blocked) }
	if !f.configurationInventoryValid(s) { return 400,errors.New("invalid configuration inventory") }
	if len(configurationDiff(f.configurationSnapshotLocked(),s))==0 { return 409,errors.New("no configuration changes") }
	// Do not overwrite operator modifications or a replaced/missing journal.
	b,err:=readConfigurationFile(f.configurationPath)
	if err!=nil || sha256.Sum256(b)!=f.configFileHash { return 409,errors.New("configuration journal changed on disk; reconcile offline") }
	rev,err:=newConfigurationRevision()
	if err!=nil { return 409,errors.New("cannot allocate configuration revision") }
	j:=configurationJournal{SchemaVersion:1, Binding:f.configJournal.Binding,
		Versions:append([]configurationEntry{{ConfigurationVersion:ConfigurationVersion{Revision:rev, CreatedAt:time.Now().UTC(), Action:action, RestoredFrom:restored}, Snapshot:copyConfiguration(s)}}, f.configJournal.Versions...)}
	if len(j.Versions)>configurationHistoryLimit { j.Versions=j.Versions[:configurationHistoryLimit] }
	hash,err:=writeConfigurationFile(f.configurationPath,j)
	if err!=nil { return 409,errors.New("cannot persist configuration; no changes applied") }
	f.publishConfiguration(&j,hash)
	return 200,nil
}
func (f *Fleet) ApplyConfiguration(d ConfigurationApply) (int,error) {
	f.mu.Lock();defer f.mu.Unlock()
	p,status,err:=f.previewConfigurationLocked(d.ConfigurationDraft)
	if err!=nil { return status,err }
	if p.Review!=d.Review { return 409,errors.New("configuration review does not match; preview again") }
	return f.saveConfigurationLocked(d.Configuration,"apply","")
}
func (f *Fleet) RollbackConfiguration(d ConfigurationRollback) (int,error) {
	f.mu.Lock();defer f.mu.Unlock()
	s,ok:=f.configurationVersionLocked(d.TargetRevision)
	if !ok { return 404,errors.New("configuration version not retained") }
	p,status,err:=f.previewConfigurationLocked(ConfigurationDraft{Revision:d.Revision,Configuration:s})
	if err!=nil { return status,err }
	if p.Review!=d.Review { return 409,errors.New("rollback review does not match; preview again") }
	return f.saveConfigurationLocked(s,"rollback",d.TargetRevision)
}
