package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"ant-queen/internal/store"
)

// Per-user connectors: each person connects their own account at the connector's OAuth 2.0
// provider (authorization code with PKCE), and /v1/mcp sends that person's token upstream, so
// the upstream applies the person's own permissions. The browser part of the flow needs no
// gateway session: the person opens a short-lived connect link the gateway gave them over their
// authenticated MCP or /v1/connectors response, and the account they sign in with must have the
// same e-mail address as their gateway identity.

const (
	connectTicketTTL = 15 * time.Minute
	oauthStateTTL    = 10 * time.Minute
	// A token this close to its expiry is refreshed before use.
	tokenRefreshMargin = time.Minute
	oauthMetaTTL       = 10 * time.Minute
	connectTicketScope = "connector-connect"
	// connectTool is the tool a per_user connector offers someone who has not connected yet.
	connectTool = "connect_account"
)

var errNotConnected = errors.New("not connected")

type oauthMeta struct {
	Issuer        string `json:"issuer"`
	Authorization string `json:"authorization_endpoint"`
	Token         string `json:"token_endpoint"`
	UserInfo      string `json:"userinfo_endpoint"`
	at            time.Time
}

type oauthMetaCache struct {
	mu      sync.Mutex
	entries map[string]oauthMeta
}

// discover reads the issuer's OpenID Connect metadata. The endpoints the gateway calls itself
// pass the connector network policy.
func (g *Gateway) discover(ctx context.Context, issuer string) (oauthMeta, error) {
	issuer = strings.TrimSuffix(issuer, "/")
	g.oauthMeta.mu.Lock()
	if g.oauthMeta.entries == nil {
		g.oauthMeta.entries = map[string]oauthMeta{}
	}
	m, ok := g.oauthMeta.entries[issuer]
	g.oauthMeta.mu.Unlock()
	if ok && time.Since(m.at) < oauthMetaTTL {
		return m, nil
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, issuer+"/.well-known/openid-configuration", nil)
	if e != nil {
		return oauthMeta{}, e
	}
	resp, e := g.connectorClient().Do(req)
	if e != nil {
		return oauthMeta{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return oauthMeta{}, fmt.Errorf("issuer metadata answered HTTP %d", resp.StatusCode)
	}
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); e != nil {
		return oauthMeta{}, errors.New("issuer metadata is not valid JSON")
	}
	net := NewConnectorNet(g.Config.Connectors)
	if m.Authorization == "" || m.Token == "" || net.CheckURL(m.Token) != nil || (m.UserInfo != "" && net.CheckURL(m.UserInfo) != nil) {
		return oauthMeta{}, errors.New("issuer metadata lacks usable endpoints")
	}
	if u, e := url.Parse(m.Authorization); e != nil || u.Scheme != "https" && !(u.Scheme == "http" && g.Config.Connectors.AllowInsecureLocalhost) {
		return oauthMeta{}, errors.New("issuer authorization endpoint must be https")
	}
	m.at = time.Now()
	g.oauthMeta.mu.Lock()
	g.oauthMeta.entries[issuer] = m
	g.oauthMeta.mu.Unlock()
	return m, nil
}

// auditConnection records what happens to a person's connection to a connector in the audit log, so
// who linked which account, when, and how it ended can be answered later. actor is the person (a
// users.id) and target names the connector. rid is the request's ID, or empty for something the gateway
// did by itself.
func (g *Gateway) auditConnection(ctx context.Context, rid, actor, action, target string) error {
	if rid == "" {
		rid = store.ID()
	}
	return g.Store.Audit(ctx, actor, action, target, rid)
}

// auditText quotes text from the provider (an account name) for the audit log: bounded, one line.
func auditText(s string) string {
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100]) + "…"
	}
	return strconv.Quote(s)
}

// The PKCE verifier proves, at the token endpoint, that whoever redeems the authorization code is who
// started the sign-in, so it must not be readable from the database while the code is in flight. It is
// sealed under the gateway's key, bound to its state row so a sealed verifier cannot be moved to
// another, like the credentials of providers and connectors.
const pkceScope = "connector-pkce"

func pkceAAD(state string) string { return pkceScope + ":" + store.Hash(state) }

func (g *Gateway) sealVerifier(state, verifier string) (string, error) {
	sealed, e := g.Store.Cipher.Seal([]byte(verifier), pkceAAD(state))
	if e != nil {
		return "", e
	}
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (g *Gateway) openVerifier(state, stored string) (string, error) {
	raw, e := base64.RawURLEncoding.DecodeString(stored)
	if e != nil {
		return "", e
	}
	b, e := g.Store.Cipher.Open(raw, pkceAAD(state))
	return string(b), e
}

func randomToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (g *Gateway) publicURL() string { return strings.TrimSuffix(g.Config.PublicURL, "/") }

func (g *Gateway) redirectURI() string { return g.publicURL() + "/connectors/oauth/callback" }

type connectTicket struct {
	Connector string `json:"c"`
	User      string `json:"u"`
	Expires   int64  `json:"e"`
}

// connectURL is a link that starts connecting this person's account to a per_user connector.
// It is sealed, names the person and expires, so it is handed out only in that person's own
// authenticated responses.
func (g *Gateway) connectURL(connector, user string) string {
	b, _ := json.Marshal(connectTicket{connector, user, time.Now().Add(connectTicketTTL).Unix()})
	sealed, e := g.Store.Cipher.Seal(b, connectTicketScope)
	if e != nil {
		return ""
	}
	return g.publicURL() + "/connectors/connect?t=" + base64.RawURLEncoding.EncodeToString(sealed)
}

// ConnectorConnect (GET /connectors/connect?t=…) sends the browser to the provider's sign-in.
func (g *Gateway) ConnectorConnect(w http.ResponseWriter, r *http.Request) {
	raw, e := base64.RawURLEncoding.DecodeString(r.URL.Query().Get("t"))
	var t connectTicket
	if e == nil {
		var b []byte
		if b, e = g.Store.Cipher.Open(raw, connectTicketScope); e == nil {
			e = json.Unmarshal(b, &t)
		}
	}
	if e != nil || time.Now().Unix() > t.Expires {
		connectPage(w, 400, "This link has expired", "Ask Ant Code for a new link to connect your account.")
		return
	}
	ctx := r.Context()
	c, e := g.Store.Connector(ctx, t.Connector)
	if e != nil || !c.Enabled || c.Auth != store.ConnectorPerUser {
		connectPage(w, 404, "Connector unavailable", "This connector is not available for connecting accounts.")
		return
	}
	m, e := g.discover(ctx, c.OAuthIssuer)
	if e != nil {
		slog.Warn("connector oauth discovery failed", "connector", c.Name, "error", e)
		connectPage(w, 502, "Sign-in unavailable", "The sign-in service of "+c.Name+" did not answer. Try again later.")
		return
	}
	state, verifier := randomToken(), randomToken()
	sealed, e := g.sealVerifier(state, verifier)
	if e != nil {
		connectPage(w, 503, "Sign-in unavailable", "Try again later.")
		return
	}
	if e = g.Store.CreateConnectorOAuthState(ctx, state, c.Name, t.User, sealed, oauthStateTTL); e != nil {
		connectPage(w, 503, "Sign-in unavailable", "Try again later.")
		return
	}
	sum := sha256.Sum256([]byte(verifier))
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {c.OAuthClientID},
		"redirect_uri":          {g.redirectURI()},
		"scope":                 {oauthScopes(c.OAuthScopes)},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(m.Authorization, "?") {
		sep = "&"
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, m.Authorization+sep+q.Encode(), http.StatusFound)
}

// oauthScopes always asks for openid and email: the callback compares the account's e-mail
// address with the person's gateway identity.
func oauthScopes(configured string) string {
	scopes := strings.Fields(configured)
	for _, s := range []string{"openid", "email"} {
		if !slices.Contains(scopes, s) {
			scopes = append(scopes, s)
		}
	}
	return strings.Join(scopes, " ")
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
}

// tokenRequest posts to the provider's token endpoint with the client's credentials.
func (g *Gateway) tokenRequest(ctx context.Context, c store.Connector, form url.Values) (store.ConnectorToken, error) {
	m, e := g.discover(ctx, c.OAuthIssuer)
	if e != nil {
		return store.ConnectorToken{}, e
	}
	secret, e := g.Store.ConnectorCredential(ctx, c.Name)
	if e != nil {
		return store.ConnectorToken{}, errors.New("connector client secret unavailable")
	}
	form.Set("client_id", c.OAuthClientID)
	if secret != "" {
		form.Set("client_secret", secret)
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, m.Token, strings.NewReader(form.Encode()))
	if e != nil {
		return store.ConnectorToken{}, e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, e := g.connectorClient().Do(req)
	if e != nil {
		return store.ConnectorToken{}, e
	}
	defer resp.Body.Close()
	var out tokenResponse
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out)
	if resp.StatusCode == 400 || resp.StatusCode == 401 {
		if out.Error == "invalid_grant" || out.Error == "unauthorized_client" || out.Error == "invalid_client" {
			return store.ConnectorToken{}, fmt.Errorf("%w: %s", store.ErrTokenRevoked, out.Error)
		}
	}
	if resp.StatusCode != 200 || out.AccessToken == "" {
		return store.ConnectorToken{}, fmt.Errorf("token endpoint answered HTTP %d %s", resp.StatusCode, out.Error)
	}
	t := store.ConnectorToken{AccessToken: out.AccessToken, RefreshToken: out.RefreshToken}
	if out.ExpiresIn > 0 {
		t.Expiry = time.Now().Add(time.Duration(out.ExpiresIn) * time.Second)
	}
	return t, nil
}

type userInfo struct {
	Email         string          `json:"email"`
	EmailVerified json.RawMessage `json:"email_verified"`
	Username      string          `json:"preferred_username"`
	Name          string          `json:"name"`
	Subject       string          `json:"sub"`
}

// emailUnverified is true when the provider says the address is not verified: the claim is present
// and not true. A provider that does not send the claim at all is not held to it, as many do not.
func (u userInfo) emailUnverified() bool {
	if len(u.EmailVerified) == 0 || string(u.EmailVerified) == "null" {
		return false
	}
	var b bool
	if json.Unmarshal(u.EmailVerified, &b) == nil {
		return !b
	}
	var s string
	return json.Unmarshal(u.EmailVerified, &s) != nil || !strings.EqualFold(strings.TrimSpace(s), "true")
}

func (g *Gateway) userInfo(ctx context.Context, issuer, access string) (userInfo, error) {
	m, e := g.discover(ctx, issuer)
	if e != nil {
		return userInfo{}, e
	}
	if m.UserInfo == "" {
		return userInfo{}, errors.New("issuer has no userinfo endpoint")
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, m.UserInfo, nil)
	if e != nil {
		return userInfo{}, e
	}
	req.Header.Set("Authorization", "Bearer "+access)
	req.Header.Set("Accept", "application/json")
	resp, e := g.connectorClient().Do(req)
	if e != nil {
		return userInfo{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return userInfo{}, fmt.Errorf("userinfo answered HTTP %d", resp.StatusCode)
	}
	var u userInfo
	if e = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); e != nil {
		return userInfo{}, errors.New("userinfo is not valid JSON")
	}
	return u, nil
}

// ConnectorCallback (GET /connectors/oauth/callback) finishes connecting an account.
func (g *Gateway) ConnectorCallback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	name, user, sealed, e := g.Store.TakeConnectorOAuthState(ctx, q.Get("state"))
	if e != nil {
		connectPage(w, 400, "This sign-in has expired", "Ask Ant Code for a new link to connect your account.")
		return
	}
	// A verifier that does not open (one saved in the clear by an older version, or one moved from
	// another row) is as good as an expired sign-in: the person starts again.
	verifier, e := g.openVerifier(q.Get("state"), sealed)
	if e != nil {
		slog.Warn("connector sign-in state could not be opened", "error", e)
		connectPage(w, 400, "This sign-in has expired", "Ask Ant Code for a new link to connect your account.")
		return
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		connectPage(w, 400, "Not connected", "The sign-in was cancelled or refused. Nothing was saved.")
		return
	}
	c, e := g.Store.Connector(ctx, name)
	if e != nil || !c.Enabled || c.Auth != store.ConnectorPerUser {
		connectPage(w, 404, "Connector unavailable", "This connector is not available for connecting accounts.")
		return
	}
	t, e := g.tokenRequest(ctx, c, url.Values{"grant_type": {"authorization_code"}, "code": {q.Get("code")}, "redirect_uri": {g.redirectURI()}, "code_verifier": {verifier}})
	if e != nil {
		slog.Warn("connector token exchange failed", "connector", name, "error", e)
		connectPage(w, 502, "Not connected", "The sign-in service of "+name+" did not issue a token. Try again later.")
		return
	}
	info, e := g.userInfo(ctx, c.OAuthIssuer, t.AccessToken)
	if e != nil {
		slog.Warn("connector userinfo failed", "connector", name, "error", e)
		connectPage(w, 502, "Not connected", "The account details could not be read from "+name+". Try again later.")
		return
	}
	// The e-mail address is what ties the provider account to this person, so both addresses must be
	// theirs: the same, and vouched for by the identity providers (email_verified). Without that, whoever
	// can type an address into a profile could link, or be linked to, someone else's account.
	email, verified, e := g.Store.UserEmail(ctx, user)
	reason, shown := "", ""
	switch {
	case e != nil || email == "" || !strings.EqualFold(strings.TrimSpace(info.Email), strings.TrimSpace(email)):
		reason = "email_mismatch"
		shown = "The " + name + " account you signed in with does not have the same e-mail address as your Ant Code sign-in. Sign in to " + name + " with your own account and try again."
	case !verified && !g.Config.Auth.AllowUnverifiedEmail:
		reason = "gateway_email_unverified"
		shown = "Your Ant Code sign-in has no verified e-mail address, so " + name + " cannot be matched to you. Ask your administrator to turn on e-mail verification at your identity provider."
	case info.emailUnverified():
		reason = "provider_email_unverified"
		shown = "The e-mail address of your " + name + " account is not verified at " + name + ". Verify it there and try again."
	}
	if reason != "" {
		slog.Warn("connector account refused", "connector", name, "user_id", user, "reason", reason)
		// A refusal is the interesting event if someone tries to link an account that is not theirs.
		// The attempt is refused whether or not it can be recorded.
		refused := fmt.Sprintf("%s reason=%s account=%s", name, reason, auditText(firstNonEmpty(info.Username, info.Name, info.Subject)))
		if ae := g.auditConnection(ctx, r.Header.Get("X-Request-ID"), user, "connector.connect_refused", refused); ae != nil {
			slog.Error("connector audit unavailable", "action", "connector.connect_refused", "error", ae)
		}
		connectPage(w, 403, "Not connected", shown)
		return
	}
	t.Account = firstNonEmpty(info.Username, info.Name, info.Email, info.Subject)
	if e = g.Store.SaveConnectorToken(ctx, name, user, t); e != nil {
		connectPage(w, 503, "Not connected", "The connection could not be saved. Try again later.")
		return
	}
	// Linking an account gives the gateway standing to act as that person at the connector, so it must
	// leave a record: like a sign-in, a connection that cannot be recorded is not kept.
	if e = g.auditConnection(ctx, r.Header.Get("X-Request-ID"), user, "connector.connect", fmt.Sprintf("%s account=%s", name, auditText(t.Account))); e != nil {
		slog.Error("connector audit unavailable; the connection was removed", "connector", name, "user_id", user, "error", e)
		_ = g.Store.DeleteConnectorToken(ctx, name, user)
		connectPage(w, 503, "Not connected", "The connection could not be recorded. Try again later.")
		return
	}
	slog.Info("connector account connected", "connector", name, "user_id", user)
	connectPage(w, 200, "Connected", "Your "+name+" account "+t.Account+" is connected. You can close this page and go back to Ant Code.")
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// userToken returns a person's current access token for a per_user connector, refreshing it when
// it is about to expire; errNotConnected when they have not connected (or their connection ended).
func (g *Gateway) userToken(ctx context.Context, c store.Connector, user string) (string, error) {
	t, e := g.Store.ConnectorToken(ctx, c.Name, user)
	if errors.Is(e, store.ErrNotFound) {
		return "", errNotConnected
	}
	if e != nil {
		return "", e
	}
	due := func(t store.ConnectorToken) bool {
		return !t.Expiry.IsZero() && time.Until(t.Expiry) < tokenRefreshMargin
	}
	if !due(t) {
		return t.AccessToken, nil
	}
	t, e = g.Store.RefreshConnectorToken(ctx, c.Name, user, due, func(old store.ConnectorToken) (store.ConnectorToken, error) {
		if old.RefreshToken == "" {
			return store.ConnectorToken{}, store.ErrTokenRevoked
		}
		return g.tokenRequest(ctx, c, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {old.RefreshToken}})
	})
	if errors.Is(e, store.ErrNotFound) {
		slog.Info("connector connection ended at refresh", "connector", c.Name, "user_id", user)
		// The provider refused the refresh token, so the gateway dropped the connection on its own.
		if ae := g.auditConnection(ctx, "", user, "connector.connection_ended", c.Name+" reason=refresh_refused"); ae != nil {
			slog.Error("connector audit unavailable", "action", "connector.connection_ended", "error", ae)
		}
		return "", errNotConnected
	}
	if e != nil {
		return "", e
	}
	return t.AccessToken, nil
}

var connectTemplate = template.Must(template.New("connect").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}} · Ant Queen</title>
<style>
:root{color-scheme:light dark;--bg:#f7f7f5;--card:#fff;--text:#1c1c1a;--muted:#5f5f5a;--line:#e2e2dd}
@media (prefers-color-scheme:dark){:root{--bg:#161615;--card:#1f1f1d;--text:#ececea;--muted:#a3a39e;--line:#33332f}}
body{margin:0;min-height:100vh;display:grid;place-items:center;background:var(--bg);color:var(--text);font:16px/1.5 system-ui,sans-serif;padding:16px}
main{max-width:440px;width:100%;background:var(--card);border:1px solid var(--line);border-radius:12px;padding:28px}
h1{font-size:20px;margin:0 0 8px}p{margin:0;color:var(--muted)}
</style></head>
<body><main><h1>{{.Title}}</h1><p>{{.Message}}</p></main></body></html>`))

func connectPage(w http.ResponseWriter, status int, title, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	w.WriteHeader(status)
	_ = connectTemplate.Execute(w, map[string]string{"Title": title, "Message": message})
}

type connectionView struct {
	Name       string `json:"name"`
	Auth       string `json:"auth"`
	Connected  bool   `json:"connected"`
	Account    string `json:"account,omitempty"`
	ConnectURL string `json:"connect_url,omitempty"`
}

// Connections (GET /v1/connectors) lists the connectors the caller may use and, for per_user
// ones, whether their account is connected, with a link to connect it.
func (g *Gateway) Connections(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	k, e := g.findKey(ctx, token(r))
	if e != nil {
		status, code, message := authFailure(e)
		writeError(w, status, code, message)
		return
	}
	connectors, _, e := g.usable(ctx, k)
	if e != nil {
		writeError(w, 503, "connectors_unavailable", "Connectors could not be loaded")
		return
	}
	out := []connectionView{}
	for _, c := range connectors {
		v := connectionView{Name: c.Name, Auth: c.Auth, Connected: true}
		if c.Auth == store.ConnectorPerUser {
			t, err := g.Store.ConnectorToken(ctx, c.Name, *k.Owner)
			v.Connected, v.Account = err == nil, t.Account
			if !v.Connected {
				v.ConnectURL = g.connectURL(c.Name, *k.Owner)
			}
		}
		out = append(out, v)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"connectors": out})
}

// Disconnect (DELETE /v1/connectors/{name}/connection) forgets the caller's tokens for a connector.
// The grant at the provider stays until the person revokes it there.
func (g *Gateway) Disconnect(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	k, e := g.findKey(ctx, token(r))
	if e != nil {
		status, code, message := authFailure(e)
		writeError(w, status, code, message)
		return
	}
	if k.Owner == nil {
		writeError(w, 404, "not_connected", "This credential has no personal connections")
		return
	}
	name := chi.URLParam(r, "name")
	switch e := g.Store.DeleteConnectorToken(ctx, name, *k.Owner); {
	case errors.Is(e, store.ErrNotFound):
		writeError(w, 404, "not_connected", "Not connected to this connector")
	case e != nil:
		writeError(w, 503, "connectors_unavailable", "The connection could not be removed")
	default:
		slog.Info("connector account disconnected", "connector", name, "user_id", *k.Owner)
		// Disconnecting only takes access away, so an audit failure does not undo it or fail the call.
		if ae := g.auditConnection(ctx, r.Header.Get("X-Request-ID"), *k.Owner, "connector.disconnect", name); ae != nil {
			slog.Error("connector audit unavailable", "action", "connector.disconnect", "error", ae)
		}
		w.WriteHeader(204)
	}
}
