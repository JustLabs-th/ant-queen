package httptransport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"ant-queen/internal/config"
	"ant-queen/internal/identity"
	"ant-queen/internal/store"
)

// The Owner's side of the SSO settings page: save the connection to the identity provider, check it,
// or go back to the config file's values. Saving first checks the connection, so a typo cannot
// lock everyone out of the Admin UI. The config file stays the way back in: reset removes what was
// set here, and so does deleting the "sso" row of the settings table.

type ssoInput struct {
	Issuer          string `json:"issuer"`
	ClientID        string `json:"client_id"`
	ClientSecret    string `json:"client_secret"`
	ServiceAudience string `json:"service_audience"`
	DeviceClientID  string `json:"device_client_id"`
	GroupsClaim     string `json:"groups_claim"`
}

type ssoStep struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type ssoResult struct {
	OK    bool      `json:"ok"`
	Steps []ssoStep `json:"steps"`
}

func (in *ssoInput) clean() string {
	in.Issuer = strings.TrimRight(strings.TrimSpace(in.Issuer), "/")
	in.ClientID = strings.TrimSpace(in.ClientID)
	in.ServiceAudience = strings.TrimSpace(in.ServiceAudience)
	in.DeviceClientID = strings.TrimSpace(in.DeviceClientID)
	in.GroupsClaim = strings.TrimSpace(in.GroupsClaim)
	if in.Issuer != "" {
		u, e := url.Parse(in.Issuer)
		if e != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "issuer is the identity provider's address, such as https://sso.example.com/realms/main"
		}
	}
	for _, v := range []string{in.ClientID, in.ServiceAudience, in.DeviceClientID, in.GroupsClaim} {
		if len(v) > 200 || strings.ContainsAny(v, " \t\r\n") {
			return "client IDs, the audience and the groups claim have no spaces and are at most 200 characters"
		}
	}
	if len(in.ClientSecret) > 500 {
		return "client secret is too long"
	}
	return ""
}

// storedFor returns the saved settings with this request's values applied, and the client secret
// that would then be in use (empty means "the stored or config one").
func (a *Admin) candidate(ctx context.Context, in ssoInput) (store.SSOSettings, string, config.Auth, error) {
	cur, e := a.Store.Settings(ctx)
	if e != nil {
		return store.SSOSettings{}, "", config.Auth{}, e
	}
	next := store.SSOSettings{
		Issuer: in.Issuer, ClientID: in.ClientID, ServiceAudience: in.ServiceAudience,
		DeviceClientID: in.DeviceClientID, GroupsClaim: in.GroupsClaim,
		ClientSecretSeal: cur.SSO.ClientSecretSeal,
	}
	secret, e := a.Store.ClientSecret(next)
	if e != nil {
		return store.SSOSettings{}, "", config.Auth{}, e
	}
	if in.ClientSecret != "" {
		secret = in.ClientSecret
	}
	return next, in.ClientSecret, identity.Override(a.Config.Auth, next, secret), nil
}

// checkSSO tests a connection: the provider's discovery document, then the client's credentials.
func checkSSO(ctx context.Context, c config.Auth) ssoResult {
	res := ssoResult{}
	add := func(name string, ok bool, detail string) bool {
		res.Steps = append(res.Steps, ssoStep{name, ok, detail})
		return ok
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if c.Issuer == "" || c.ClientID == "" || c.ClientSecret == "" {
		add("Settings", false, "Issuer, client ID and client secret are all needed.")
		return res
	}
	p, e := oidc.NewProvider(ctx, c.Issuer)
	if e != nil {
		add("Discovery", false, "Could not read "+c.Issuer+"/.well-known/openid-configuration. "+shorten(e.Error()))
		return res
	}
	add("Discovery", true, "Found the provider’s configuration at "+c.Issuer+".")
	var doc struct {
		Token string `json:"token_endpoint"`
		Auth  string `json:"authorization_endpoint"`
		JWKS  string `json:"jwks_uri"`
	}
	if p.Claims(&doc) != nil || doc.Token == "" || doc.Auth == "" || doc.JWKS == "" {
		add("Endpoints", false, "The configuration lacks an authorization, token or JWKS address.")
		return res
	}
	add("Endpoints", true, "Authorization, token and key addresses are present.")
	ok, detail := clientCheck(ctx, doc.Token, c.ClientID, c.ClientSecret)
	add("Client", ok, detail)
	res.OK = true
	for _, s := range res.Steps {
		res.OK = res.OK && s.OK
	}
	return res
}

// clientCheck asks the token endpoint for a client-credentials token. The provider answers
// invalid_client when the ID or secret is wrong; any other answer means it knows the client.
func clientCheck(ctx context.Context, tokenURL, id, secret string) (bool, string) {
	form := url.Values{"grant_type": {"client_credentials"}}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if e != nil {
		return false, "Could not build the request."
	}
	req.SetBasicAuth(url.QueryEscape(id), url.QueryEscape(secret))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return false, "Could not reach the token endpoint. " + shorten(e.Error())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var out struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &out)
	switch {
	case resp.StatusCode == http.StatusOK:
		return true, "The client ID and secret are accepted."
	case out.Error == "invalid_client" || resp.StatusCode == http.StatusUnauthorized:
		return false, "The provider rejected the client ID or secret."
	case resp.StatusCode >= 500:
		return false, "The provider’s token endpoint returned an error."
	default:
		// For example unauthorized_client: the client is known, it just has no service account.
		return true, "The client ID and secret are accepted."
	}
}

func shorten(s string) string {
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// TestSSO checks the values in the body (blank ones fall back to what is in force, a blank secret
// to the stored one) without saving anything.
func (a *Admin) TestSSO(w http.ResponseWriter, r *http.Request) {
	var in ssoInput
	if !decode(w, r, &in) {
		return
	}
	if msg := in.clean(); msg != "" {
		http.Error(w, msg, 400)
		return
	}
	_, _, cfg, e := a.candidate(r.Context(), in)
	if e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, checkSSO(r.Context(), cfg))
}

// PutSSO saves the connection after it passes the check.
func (a *Admin) PutSSO(w http.ResponseWriter, r *http.Request) {
	var in ssoInput
	if !decode(w, r, &in) {
		return
	}
	if msg := in.clean(); msg != "" {
		http.Error(w, msg, 400)
		return
	}
	next, secret, cfg, e := a.candidate(r.Context(), in)
	if e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	if a.Config.Auth.Mode == "oidc" {
		if res := checkSSO(r.Context(), cfg); !res.OK {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(res)
			return
		}
	}
	changed := []string{}
	for name, v := range map[string]string{"issuer": in.Issuer, "client_id": in.ClientID, "service_audience": in.ServiceAudience, "device_client_id": in.DeviceClientID, "groups_claim": in.GroupsClaim} {
		if v != "" {
			changed = append(changed, name+"="+v)
		}
	}
	if secret != "" {
		changed = append(changed, "client_secret=changed")
	}
	if !a.audit(w, r, "settings.sso", strings.Join(changed, " ")) {
		return
	}
	if e := a.Store.SaveSSO(r.Context(), next, secret); e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	a.respondSettings(w, r)
}

// DeleteSSO removes everything set here, so the config file's values apply again.
func (a *Admin) DeleteSSO(w http.ResponseWriter, r *http.Request) {
	if !a.audit(w, r, "settings.sso_reset", "back to the config file") {
		return
	}
	if e := a.Store.SaveSSO(r.Context(), store.SSOSettings{}, ""); e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	a.respondSettings(w, r)
}

func (a *Admin) respondSettings(w http.ResponseWriter, r *http.Request) {
	v, e := a.Store.Settings(r.Context())
	if e != nil {
		http.Error(w, "settings unavailable", 503)
		return
	}
	respond(w, a.settingsView(r.Context(), v))
}
