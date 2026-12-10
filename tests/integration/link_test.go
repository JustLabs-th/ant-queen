package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"ant-queen/internal/identity"
	"ant-queen/internal/link"
	"ant-queen/internal/store"
)

// The worker link against a real database: enrolling, authenticating, who may drive what, the Admin
// API, and a whole drive through the relay. docs/worker-link.md describes what is being checked.

type testPeople map[string]identity.Principal

func (p testPeople) BearerPrincipal(_ context.Context, raw string) (identity.Principal, error) {
	if who, ok := p[raw]; ok {
		return who, nil
	}
	return identity.Principal{}, errors.New("unknown token")
}

func secretHash(secret string) string { return store.Hash(secret) }

func TestEnrollmentAndWorkerCredentials(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store

	token, _, e := s.CreateEnrollment(ctx, "build", nil, "", 0)
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e := s.CreateEnrollment(ctx, "bad label!", nil, "", 0); e == nil {
		t.Fatal("a label is a short word")
	}
	// Only the hash of the token is stored.
	var n int
	if e := s.DB.QueryRow(ctx, `SELECT count(*) FROM worker_enrollments WHERE token_hash = $1`, token).Scan(&n); e != nil || n != 0 {
		t.Fatalf("the token itself must not be stored (rows with it: %d, %v)", n, e)
	}

	if _, e := s.Enroll(ctx, "ew_unknown", secretHash("x"), "10.0.0.1"); !errors.Is(e, store.ErrBadEnrollment) {
		t.Fatalf("unknown token: %v", e)
	}
	w, e := s.Enroll(ctx, token, secretHash("s1"), "10.0.0.5")
	if e != nil {
		t.Fatal(e)
	}
	if !strings.HasPrefix(w.ID, "wk_") || w.Label != "build" || w.LastAddr != "10.0.0.5" {
		t.Fatalf("worker: %+v", w)
	}
	if _, e := s.Enroll(ctx, token, secretHash("s2"), ""); !errors.Is(e, store.ErrBadEnrollment) {
		t.Fatalf("a token works once: %v", e)
	}

	// An expired token is as good as none.
	old, _, _ := s.CreateEnrollment(ctx, "build", nil, "", time.Hour)
	if _, e := s.DB.Exec(ctx, `UPDATE worker_enrollments SET expires_at = now() - interval '1 minute' WHERE token_hash = $1`, store.Hash(old)); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Enroll(ctx, old, secretHash("s3"), ""); !errors.Is(e, store.ErrBadEnrollment) {
		t.Fatalf("expired: %v", e)
	}

	// The secret is checked against its hash; the wrong one and an unknown id look the same.
	if _, e := s.AuthenticateWorker(ctx, w.ID, "s1", "10.0.0.9"); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AuthenticateWorker(ctx, w.ID, "wrong", ""); !errors.Is(e, store.ErrBadWorker) {
		t.Fatalf("wrong secret: %v", e)
	}
	if _, e := s.AuthenticateWorker(ctx, "wk_nope", "s1", ""); !errors.Is(e, store.ErrBadWorker) {
		t.Fatalf("unknown worker: %v", e)
	}
	again, _ := s.Worker(ctx, w.ID)
	if again.LastAddr != "10.0.0.9" || again.LastSeenAt == nil {
		t.Fatalf("last seen is recorded: %+v", again)
	}

	// Rotating keeps the old secret for a grace period, then not.
	if e := s.RotateWorkerSecret(ctx, w.ID, secretHash("s1-new")); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AuthenticateWorker(ctx, w.ID, "s1-new", ""); e != nil {
		t.Fatalf("the new secret works: %v", e)
	}
	if _, e := s.AuthenticateWorker(ctx, w.ID, "s1", ""); e != nil {
		t.Fatalf("the old one still works for a while: %v", e)
	}
	if _, e := s.DB.Exec(ctx, `UPDATE workers SET prev_valid_until = now() - interval '1 second' WHERE id = $1`, w.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AuthenticateWorker(ctx, w.ID, "s1", ""); !errors.Is(e, store.ErrBadWorker) {
		t.Fatalf("the old secret is gone after the grace period: %v", e)
	}

	// A revoked worker never authenticates.
	if e := s.RevokeWorker(ctx, w.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := s.AuthenticateWorker(ctx, w.ID, "s1-new", ""); !errors.Is(e, store.ErrBadWorker) {
		t.Fatalf("revoked: %v", e)
	}
	if e := s.RevokeWorker(ctx, "wk_nope"); !errors.Is(e, store.ErrNotFound) {
		t.Fatalf("revoking nothing: %v", e)
	}
}

func TestWhoMayDriveWhichWorker(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store
	mk := func(label string) store.Worker {
		tok, _, _ := s.CreateEnrollment(ctx, label, nil, "", 0)
		w, e := s.Enroll(ctx, tok, secretHash(label), "")
		if e != nil {
			t.Fatal(e)
		}
		return w
	}
	build, desk := mk("build"), mk("frontdesk")
	str := func(v string) *string { return &v }
	alice := store.Subject{UserID: "u_alice", Groups: []string{"builders"}}
	may := func(who store.Subject, w store.Worker) store.DriveGrant {
		t.Helper()
		g, e := s.MayDrive(ctx, who, w)
		if e != nil {
			t.Fatal(e)
		}
		return g
	}

	if may(alice, build).Allowed {
		t.Fatal("default deny")
	}
	// A grant to a group, for a label.
	if _, e := s.GrantAccess(ctx, "group", "builders", nil, str("build"), nil, ""); e != nil {
		t.Fatal(e)
	}
	if !may(alice, build).Allowed || may(alice, desk).Allowed {
		t.Fatal("the label's workers only")
	}
	if may(store.Subject{UserID: "u_bob"}, build).Allowed {
		t.Fatal("someone outside the group")
	}
	// A grant to the person for one worker, with a role attached, wins over the group's plain one.
	if _, e := s.GrantAccess(ctx, "user", "u_alice", str(build.ID), nil, str("deployer"), ""); e != nil {
		t.Fatal(e)
	}
	if g := may(alice, build); !g.Allowed || g.Role == nil || *g.Role != "deployer" {
		t.Fatalf("the attached role applies: %+v", g)
	}
	// Granting again updates the role rather than adding a second row.
	if _, e := s.GrantAccess(ctx, "user", "u_alice", str(build.ID), nil, nil, ""); e != nil {
		t.Fatal(e)
	}
	list, _ := s.AccessList(ctx)
	if len(list) != 2 {
		t.Fatalf("grants: %+v", list)
	}
	// A service client.
	if _, e := s.GrantAccess(ctx, "client", "ci-bot", nil, str("build"), nil, ""); e != nil {
		t.Fatal(e)
	}
	if !may(store.Subject{Client: "ci-bot"}, build).Allowed {
		t.Fatal("a client grant")
	}
	// Exactly one of worker or label.
	if _, e := s.GrantAccess(ctx, "group", "g", nil, nil, nil, ""); e == nil {
		t.Fatal("a grant names a worker or a label")
	}
	if _, e := s.GrantAccess(ctx, "group", "g", str("a"), str("b"), nil, ""); e == nil {
		t.Fatal("not both")
	}

	// Revoking a grant takes the access away; a revoked worker cannot be driven at all.
	for _, a := range list {
		if a.Kind == "group" {
			if e := s.RevokeAccess(ctx, a.ID); e != nil {
				t.Fatal(e)
			}
		}
	}
	if !may(alice, build).Allowed {
		t.Fatal("the grant to the person remains")
	}
	_ = s.RevokeWorker(ctx, build.ID)
	revoked, _ := s.Worker(ctx, build.ID)
	if may(alice, revoked).Allowed {
		t.Fatal("a revoked worker cannot be driven")
	}

	// The label an Owner opened to everyone, for people and clients but not for nobody.
	if e := s.SetSetting(ctx, store.DefaultDriveLabelKey, "frontdesk"); e != nil {
		t.Fatal(e)
	}
	if !may(store.Subject{UserID: "u_new"}, desk).Allowed {
		t.Fatal("a new person may drive the open label")
	}
	if may(store.Subject{UserID: "u_new"}, mk("other")).Allowed {
		t.Fatal("only that label")
	}
	if may(store.Subject{}, desk).Allowed {
		t.Fatal("an unidentified caller is never let in")
	}
}

func TestAdminManagesWorkersAndAccess(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()

	// Enrollment: the token is shown once and works once.
	status, body, _ := f.call("POST", "/admin/api/workers/enrollments", "", `{"label":"build","ttl_hours":2}`, true)
	if status != 200 {
		t.Fatalf("enrollment: %d %s", status, body)
	}
	var enr struct{ Token string }
	_ = json.Unmarshal(body, &enr)
	if !strings.HasPrefix(enr.Token, "ew_") {
		t.Fatalf("token: %s", body)
	}
	if status, _, _ := f.call("POST", "/admin/api/workers/enrollments", "", `{"label":"bad label!"}`, true); status != 400 {
		t.Fatalf("a bad label: %d", status)
	}

	// The worker enrols itself over HTTP, as the worker program will.
	status, body, _ = f.call("POST", "/v1/link/enroll", "", `{"token":"`+enr.Token+`","secret_hash":"`+secretHash("hunter2")+`"}`, false)
	if status != 200 {
		t.Fatalf("enroll: %d %s", status, body)
	}
	var enrolled struct {
		WorkerID string `json:"worker_id"`
	}
	_ = json.Unmarshal(body, &enrolled)
	if status, _, _ := f.call("POST", "/v1/link/enroll", "", `{"token":"`+enr.Token+`","secret_hash":"`+secretHash("hunter2")+`"}`, false); status != 403 {
		t.Fatalf("a spent token: %d", status)
	}

	// Listing shows it, offline.
	status, body, _ = f.call("GET", "/admin/api/workers", "", "", true)
	var list []struct {
		ID     string
		Label  string
		Online bool
	}
	_ = json.Unmarshal(body, &list)
	if status != 200 || len(list) != 1 || list[0].ID != enrolled.WorkerID || list[0].Label != "build" || list[0].Online {
		t.Fatalf("workers: %d %s", status, body)
	}

	// Access: grant, list, and a refused grant for a user that does not exist or a worker that does not.
	grant := func(b string) (int, []byte) {
		s, out, _ := f.call("POST", "/admin/api/worker-access", "", b, true)
		return s, out
	}
	if s, out := grant(`{"kind":"group","subject":"builders","label":"build"}`); s != 200 {
		t.Fatalf("grant: %d %s", s, out)
	}
	if s, _ := grant(`{"kind":"user","subject":"nobody-by-that-id","label":"build"}`); s != 400 {
		t.Fatalf("a user grant names an existing user: %d", s)
	}
	if s, _ := grant(`{"kind":"group","subject":"g","worker":"wk_nope"}`); s != 400 {
		t.Fatalf("an unknown worker: %d", s)
	}
	if s, _ := grant(`{"kind":"group","subject":"g"}`); s != 400 {
		t.Fatalf("a grant needs a worker or a label: %d", s)
	}
	status, body, _ = f.call("GET", "/admin/api/worker-access", "", "", true)
	var acc []struct {
		ID      int64
		Subject string
	}
	_ = json.Unmarshal(body, &acc)
	if status != 200 || len(acc) != 1 || acc[0].Subject != "builders" {
		t.Fatalf("access: %d %s", status, body)
	}
	if s, _, _ := f.call("DELETE", "/admin/api/worker-access/"+itoa(acc[0].ID), "", "", true); s != 204 {
		t.Fatalf("revoke access: %d", s)
	}

	// The open label is an Owner setting.
	if s, b, _ := f.call("PUT", "/admin/api/settings", "", `{"default_drive_label":"frontdesk"}`, true); s != 200 && s != 204 {
		t.Fatalf("setting the open label: %d %s", s, b)
	}
	st, _ := f.rt.Store.Settings(ctx)
	if st.DefaultDriveLabel != "frontdesk" {
		t.Fatalf("settings: %+v", st)
	}
	if s, _, _ := f.call("PUT", "/admin/api/settings", "", `{"default_drive_label":"bad label!"}`, true); s != 400 {
		t.Fatalf("a bad label: %d", s)
	}

	// Revoking the worker.
	if s, _, _ := f.call("POST", "/admin/api/workers/"+enrolled.WorkerID+"/revoke", "", "", true); s != 204 {
		t.Fatalf("revoke: %d", s)
	}
	if _, e := f.rt.Store.AuthenticateWorker(ctx, enrolled.WorkerID, "hunter2", ""); !errors.Is(e, store.ErrBadWorker) {
		t.Fatalf("revoked worker: %v", e)
	}

	// Everything above is in the audit trail.
	rows, _ := f.rt.Store.JSONRows(ctx, `SELECT row_to_json(t) FROM (SELECT action FROM audit_events ORDER BY id) t`)
	var actions []string
	for _, r := range rows {
		var a struct{ Action string }
		_ = json.Unmarshal(r, &a)
		actions = append(actions, a.Action)
	}
	for _, want := range []string{"worker.enrollment_create", "worker.enroll", "worker.access_grant", "worker.access_revoke", "worker.revoke", "settings.default_drive_label"} {
		found := false
		for _, a := range actions {
			found = found || a == want
		}
		if !found {
			t.Errorf("no audit event %q in %v", want, actions)
		}
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

// A whole drive through the relay with the real database behind it: a worker enrolled and connected, a
// person who has been granted access, the session recorded and audited.
func TestDrivingAWorkerEndToEnd(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	s := f.rt.Store

	people := testPeople{
		"tok-alice": {ID: "u_alice", Email: "alice@corp.test", Groups: []string{"builders"}},
		"tok-eve":   {ID: "u_eve", Email: "eve@corp.test"},
	}
	// The relay with the real store, and a fake IdP in front of it.
	lk := link.New(s, people)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/link/enroll", lk.Enroll)
	mux.HandleFunc("GET /v1/link/worker", lk.Worker)
	mux.HandleFunc("GET /v1/link/control", lk.Control)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")

	// Sessions on a worker run under the person's Drones policy.
	publishDronesPolicy(t, s, workspacePolicy())
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	label := "build"
	if _, e := s.GrantAccess(ctx, "group", "builders", nil, &label, nil, ""); e != nil {
		t.Fatal(e)
	}

	dial := func(path string, h http.Header) *websocket.Conn {
		t.Helper()
		c, _, e := websocket.Dial(ctx, wsURL+path, &websocket.DialOptions{HTTPHeader: h})
		if e != nil {
			t.Fatalf("dial %s: %v", path, e)
		}
		t.Cleanup(func() { _ = c.CloseNow() })
		return c
	}
	send := func(c *websocket.Conn, f link.Frame) {
		t.Helper()
		f.V = link.Version
		b, _ := json.Marshal(f)
		if e := c.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func(c *websocket.Conn) link.Frame {
		t.Helper()
		for {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, data, e := c.Read(rctx)
			cancel()
			if e != nil {
				t.Fatalf("read: %v", e)
			}
			var fr link.Frame
			_ = json.Unmarshal(data, &fr)
			if fr.T != link.TypePing {
				return fr
			}
		}
	}
	hello := func(extra map[string]any) link.Frame {
		b := map[string]any{"versions": map[string]int{"min": 1, "max": 1}}
		for k, v := range extra {
			b[k] = v
		}
		raw, _ := json.Marshal(b)
		return link.Frame{T: link.TypeHello, Body: raw}
	}

	// The worker connects with its real credential.
	w := dial("/v1/link/worker", nil)
	send(w, hello(map[string]any{"id": wk.ID, "secret": "the-secret"}))
	if fr := recv(w); fr.T != link.TypeWelcome {
		t.Fatalf("worker welcome: %s %s", fr.T, fr.Body)
	}
	listed, _ := s.Workers(ctx)
	if listed[0].LastSeenAt == nil {
		t.Fatal("the connection is recorded as last seen")
	}

	// Eve has no grant: refused before the upgrade. Alice's group has one.
	if _, resp, e := websocket.Dial(ctx, wsURL+"/v1/link/control?worker="+wk.ID, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer tok-eve"}}}); e == nil || resp == nil || resp.StatusCode != 403 {
		t.Fatalf("Eve must be refused: %v %v", resp, e)
	}
	c := dial("/v1/link/control?worker="+wk.ID, http.Header{"Authorization": {"Bearer tok-alice"}})
	send(c, hello(nil))
	if fr := recv(c); fr.T != link.TypeWelcome || !strings.Contains(string(fr.Body), `"online":true`) {
		t.Fatalf("welcome: %s %s", fr.T, fr.Body)
	}
	send(c, link.Frame{T: link.TypeOpen, ID: "o1"})
	sid := recv(c).S
	// The worker has no agent role, so it is told the person's policy locked: read-only.
	if open := recv(w); open.T != link.TypeOpen || open.S != sid || !strings.Contains(string(open.Body), `"sandbox":"read-only"`) {
		t.Fatalf("worker: %+v", open)
	}
	send(c, link.Frame{T: link.TypeRequest, S: sid, N: 1, ID: "r1", Body: json.RawMessage(`{"method":"model/list"}`)})
	if fr := recv(w); fr.T != link.TypeRequest || fr.ID != "r1" {
		t.Fatalf("worker: %+v", fr)
	}
	send(w, link.Frame{T: link.TypeResponse, S: sid, N: 1, ID: "r1", Body: json.RawMessage(`{"result":{}}`)})
	if fr := recv(c); fr.T != link.TypeResponse || fr.ID != "r1" {
		t.Fatalf("person: %+v", fr)
	}
	send(c, link.Frame{T: link.TypeClose, S: sid, N: 2})
	recv(w) // the close
	lk.Wait()

	// The session is recorded with its frame counts, and the audit trail has the story.
	var ended *time.Time
	var reason string
	var toWorker, toController int64
	if e := s.DB.QueryRow(ctx, `SELECT ended_at, end_reason, frames_to_worker, frames_to_controller FROM link_sessions WHERE id = $1`, sid).Scan(&ended, &reason, &toWorker, &toController); e != nil {
		t.Fatal(e)
	}
	if ended == nil || reason != "closed by the person" || toWorker != 2 || toController != 1 {
		t.Fatalf("session record: ended=%v reason=%q frames=%d/%d", ended, reason, toWorker, toController)
	}
	rows, _ := s.JSONRows(ctx, `SELECT row_to_json(t) FROM (SELECT actor || ' ' || action AS line FROM audit_events WHERE action LIKE 'link.%' ORDER BY id) t`)
	var lines []string
	for _, r := range rows {
		var l struct{ Line string }
		_ = json.Unmarshal(r, &l)
		lines = append(lines, l.Line)
	}
	joined := strings.Join(lines, "\n")
	for _, want := range []string{"u_eve link.refused", "u_alice link.open", "u_alice link.close"} {
		if !strings.Contains(joined, want) {
			t.Errorf("audit lacks %q:\n%s", want, joined)
		}
	}

	// Revoking the worker drops its connection.
	if e := s.RevokeWorker(ctx, wk.ID); e != nil {
		t.Fatal(e)
	}
	lk.Hub.DisconnectWorker(wk.ID, "worker revoked")
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, _, e := w.Read(rctx); e == nil {
		t.Fatal("the worker's connection should have been closed")
	}
}

// Through the real router: an Owner's publish and an Admin's change to worker access end the sessions they affect
// at once, before the person sends anything.
func TestAdminChangesEndWorkerSessionsAtOnce(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	ctx := context.Background()
	s := f.rt.Store
	publishDronesPolicy(t, s, workspacePolicy())
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	access, e := s.GrantAccess(ctx, "client", "ai-service", &wk.ID, nil, nil, "")
	if e != nil {
		t.Fatal(e)
	}

	wsURL := "ws" + strings.TrimPrefix(f.server.URL, "http")
	dial := func(path string, h http.Header) *websocket.Conn {
		t.Helper()
		c, _, e := websocket.Dial(ctx, wsURL+path, &websocket.DialOptions{HTTPHeader: h})
		if e != nil {
			t.Fatalf("dial %s: %v", path, e)
		}
		t.Cleanup(func() { _ = c.CloseNow() })
		return c
	}
	send := func(c *websocket.Conn, body string, fr link.Frame) {
		t.Helper()
		fr.V, fr.Body = link.Version, json.RawMessage(body)
		b, _ := json.Marshal(fr)
		if e := c.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func(c *websocket.Conn) link.Frame {
		t.Helper()
		for {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, data, e := c.Read(rctx)
			cancel()
			if e != nil {
				t.Fatalf("read: %v", e)
			}
			var fr link.Frame
			_ = json.Unmarshal(data, &fr)
			if fr.T != link.TypePing {
				return fr
			}
		}
	}
	const versions = `"versions":{"min":1,"max":1}`

	w := dial("/v1/link/worker", nil)
	send(w, `{`+versions+`,"id":"`+wk.ID+`","secret":"the-secret"}`, link.Frame{T: link.TypeHello})
	recv(w)
	c := dial("/v1/link/control?worker="+wk.ID, http.Header{"Authorization": {"Bearer " + m.sign(t, map[string]any{"sub": "svc-build", "azp": "ai-service"})}})
	send(c, `{`+versions+`}`, link.Frame{T: link.TypeHello})
	recv(c)
	open := func(id string) {
		t.Helper()
		send(c, `{}`, link.Frame{T: link.TypeOpen, ID: id})
		if fr := recv(c); fr.T != link.TypeWelcome || fr.S == "" {
			t.Fatalf("open: %s %s", fr.T, fr.Body)
		}
		recv(w)
	}
	open("o1")

	m.setGroups("/org-owners")
	owner, login := oidcLogin(t, f, m)
	if login != 303 {
		t.Fatalf("owner login = %d", login)
	}
	// The Owner publishes a release that changes the company policy.
	changed := workspacePolicy()
	changed.Instructions = "Published again."
	published := map[string]store.CodexPolicy{}
	scopes := []string{"company"}
	roles, _ := s.Roles(ctx)
	for _, role := range roles {
		if role.ToolSet != "" {
			scopes = append(scopes, "role:"+role.Name)
		}
	}
	for _, scope := range scopes {
		if e := s.SaveDronesPolicyDraft(ctx, scope, changed, "qc", "qc"); e != nil {
			t.Fatal(e)
		}
		if _, e := s.ConfirmDronesPolicyDraft(ctx, scope, changed, "qc", "qc"); e != nil {
			t.Fatal(e)
		}
		published[scope] = changed
	}
	release, _ := json.Marshal(map[string]any{"policies": published, "decision": "Publish again"})
	if status, body := ownerCall(t, f, owner, "POST", "/admin/api/settings/drones-policy-release", string(release)); status != 200 {
		t.Fatalf("publish: %d %s", status, body)
	}
	if fr := recv(c); fr.T != link.TypeClose || !strings.Contains(string(fr.Body), "policy changed") {
		t.Fatalf("after publishing: %s %s", fr.T, fr.Body)
	}
	recv(w)

	// Under the new policy again; then the access that allowed it is revoked.
	open("o2")
	if status, body := ownerCall(t, f, owner, "DELETE", "/admin/api/worker-access/"+itoa(access.ID), ""); status != 204 {
		t.Fatalf("revoke: %d %s", status, body)
	}
	if fr := recv(c); fr.T != link.TypeClose || !strings.Contains(string(fr.Body), "access withdrawn") {
		t.Fatalf("after revoking: %s %s", fr.T, fr.Body)
	}
}

// A worker session's token lets the session's Codex call queen as the person who opened it, with the worker on
// the request log, and stops working when the session ends (docs/worker-codex.md).
func TestAWorkerSessionCallsQueenAsThePerson(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	ctx := context.Background()
	s := f.rt.Store
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	publishDronesPolicy(t, s, workspacePolicy())
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := s.GrantAccess(ctx, "group", "llm-users", &wk.ID, nil, nil, ""); e != nil {
		t.Fatal(e)
	}

	wsURL := "ws" + strings.TrimPrefix(f.server.URL, "http")
	dial := func(path string, h http.Header) *websocket.Conn {
		t.Helper()
		c, _, e := websocket.Dial(ctx, wsURL+path, &websocket.DialOptions{HTTPHeader: h})
		if e != nil {
			t.Fatalf("dial %s: %v", path, e)
		}
		t.Cleanup(func() { _ = c.CloseNow() })
		return c
	}
	send := func(c *websocket.Conn, body string, fr link.Frame) {
		t.Helper()
		fr.V, fr.Body = link.Version, json.RawMessage(body)
		b, _ := json.Marshal(fr)
		if e := c.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func(c *websocket.Conn) link.Frame {
		t.Helper()
		for {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, data, e := c.Read(rctx)
			cancel()
			if e != nil {
				t.Fatalf("read: %v", e)
			}
			var fr link.Frame
			_ = json.Unmarshal(data, &fr)
			if fr.T != link.TypePing {
				return fr
			}
		}
	}
	const versions = `"versions":{"min":1,"max":1}`

	w := dial("/v1/link/worker", nil)
	send(w, `{`+versions+`,"id":"`+wk.ID+`","secret":"the-secret"}`, link.Frame{T: link.TypeHello})
	recv(w)
	person := m.sign(t, map[string]any{"sub": "pat", "email": "pat@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	c := dial("/v1/link/control?worker="+wk.ID, http.Header{"Authorization": {"Bearer " + person}})
	send(c, `{`+versions+`}`, link.Frame{T: link.TypeHello})
	recv(c)
	send(c, `{}`, link.Frame{T: link.TypeOpen, ID: "o1"})
	opened := recv(c)
	if opened.T != link.TypeWelcome || opened.S == "" {
		t.Fatalf("open: %s %s", opened.T, opened.Body)
	}
	sid := opened.S
	var open struct{ Token string }
	if e := json.Unmarshal(recv(w).Body, &open); e != nil || !strings.HasPrefix(open.Token, store.SessionTokenPrefix) {
		t.Fatalf("the worker gets a session token: %q %v", open.Token, e)
	}

	// The session's Codex asks for its models with the token: the person's models.
	status, b, hdr := f.call("GET", "/v1/models", open.Token, "", false)
	if status != 200 || !strings.Contains(string(b), `"id":"fast"`) || strings.Contains(string(b), `"id":"quality"`) {
		t.Fatalf("models for the session: %d %s", status, b)
	}
	var worker *string
	if e := s.DB.QueryRow(ctx, `SELECT worker_id FROM requests WHERE id=$1`, hdr.Get("X-Request-ID")).Scan(&worker); e != nil {
		t.Fatal(e)
	}
	if worker == nil || *worker != wk.ID {
		t.Fatalf("the request log names the worker: %v", worker)
	}

	// The person closes the session: the token stops working.
	send(c, `{"reason":"done"}`, link.Frame{T: link.TypeClose, S: sid, N: 1})
	recv(w)
	if status, b, _ := f.call("GET", "/v1/models", open.Token, "", false); status != 401 {
		t.Fatalf("after the session ended: %d %s", status, b)
	}
}

// What an administrator writes a worker is for reaches its sessions as the last layer of instructions, and an edit
// ends the sessions under the old ones at once (docs/worker-codex.md, section 4).
func TestAWorkersInstructionsReachItsSessionsAndAnEditEndsThem(t *testing.T) {
	m := newOIDCMock(t)
	f := ssoFixture(t, m)
	ctx := context.Background()
	s := f.rt.Store
	svc := m.sign(t, map[string]any{"sub": "sa-ai", "azp": "ai-service"})
	if status, b, _ := f.call("PUT", "/admin/api/policies", svc, `{"name":"llm-users","allowed_models":["fast"],"rpm":100,"concurrency":8,"allowed_connectors":[]}`, false); status != 200 {
		t.Fatalf("policy: %d %s", status, b)
	}
	publishDronesPolicy(t, s, workspacePolicy())
	tok, _, _ := s.CreateEnrollment(ctx, "build", nil, "", 0)
	wk, e := s.Enroll(ctx, tok, secretHash("the-secret"), "")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := s.GrantAccess(ctx, "group", "llm-users", &wk.ID, nil, nil, ""); e != nil {
		t.Fatal(e)
	}
	if status, b, _ := f.call("PUT", "/admin/api/workers/"+wk.ID+"/instructions", svc, `{"instructions":"Builds the mobile app."}`, false); status != 204 {
		t.Fatalf("instructions: %d %s", status, b)
	}

	wsURL := "ws" + strings.TrimPrefix(f.server.URL, "http")
	dial := func(path string, h http.Header) *websocket.Conn {
		t.Helper()
		c, _, e := websocket.Dial(ctx, wsURL+path, &websocket.DialOptions{HTTPHeader: h})
		if e != nil {
			t.Fatalf("dial %s: %v", path, e)
		}
		t.Cleanup(func() { _ = c.CloseNow() })
		return c
	}
	send := func(c *websocket.Conn, body string, fr link.Frame) {
		t.Helper()
		fr.V, fr.Body = link.Version, json.RawMessage(body)
		b, _ := json.Marshal(fr)
		if e := c.Write(ctx, websocket.MessageText, b); e != nil {
			t.Fatal(e)
		}
	}
	recv := func(c *websocket.Conn) link.Frame {
		t.Helper()
		for {
			rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, data, e := c.Read(rctx)
			cancel()
			if e != nil {
				t.Fatalf("read: %v", e)
			}
			var fr link.Frame
			_ = json.Unmarshal(data, &fr)
			if fr.T != link.TypePing {
				return fr
			}
		}
	}
	const versions = `"versions":{"min":1,"max":1}`
	w := dial("/v1/link/worker", nil)
	send(w, `{`+versions+`,"id":"`+wk.ID+`","secret":"the-secret"}`, link.Frame{T: link.TypeHello})
	recv(w)
	person := m.sign(t, map[string]any{"sub": "pat", "email": "pat@example.test", "azp": "ant-code", "groups": []string{"/llm-users"}})
	c := dial("/v1/link/control?worker="+wk.ID, http.Header{"Authorization": {"Bearer " + person}})
	send(c, `{`+versions+`}`, link.Frame{T: link.TypeHello})
	recv(c)
	// open opens a session and returns it with the instructions the worker was sent for it.
	open := func(id string) (string, string) {
		t.Helper()
		send(c, `{}`, link.Frame{T: link.TypeOpen, ID: id})
		opened := recv(c)
		if opened.T != link.TypeWelcome || opened.S == "" {
			t.Fatalf("open: %s %s", opened.T, opened.Body)
		}
		var body struct{ Codex store.CodexPolicy }
		if e := json.Unmarshal(recv(w).Body, &body); e != nil {
			t.Fatal(e)
		}
		return opened.S, body.Codex.Instructions
	}
	sid, instructions := open("o1")
	if !strings.HasSuffix(instructions, "Builds the mobile app.") {
		t.Fatalf("the worker's instructions come last: %q", instructions)
	}

	if status, b, _ := f.call("PUT", "/admin/api/workers/"+wk.ID+"/instructions", svc, `{"instructions":"Runs the nightly tests."}`, false); status != 204 {
		t.Fatalf("edit: %d %s", status, b)
	}
	if fr := recv(c); fr.T != link.TypeClose || fr.S != sid || !strings.Contains(string(fr.Body), "policy changed") {
		t.Fatalf("the session under the old instructions ends: %s %s", fr.T, fr.Body)
	}
	recv(w)
	if _, instructions := open("o2"); !strings.HasSuffix(instructions, "Runs the nightly tests.") || strings.Contains(instructions, "mobile") {
		t.Fatalf("a new session gets the new instructions: %q", instructions)
	}
	if status, _, _ := f.call("PUT", "/admin/api/workers/"+wk.ID+"/instructions", svc, `{"instructions":"`+strings.Repeat("a", store.MaxWorkerInstructions+1)+`"}`, false); status != 400 {
		t.Fatalf("too long: %d", status)
	}
	if status, _, _ := f.call("PUT", "/admin/api/workers/wk_none/instructions", svc, `{"instructions":""}`, false); status != 404 {
		t.Fatalf("no such worker: %d", status)
	}
}
