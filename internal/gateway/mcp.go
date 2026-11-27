package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"ant-queen/internal/quota"
	"ant-queen/internal/store"
)

// POST /v1/mcp is an MCP server (streamable HTTP, answered as plain JSON, stateless) that
// gathers the tools of every connector the caller may use and forwards calls to them with the
// connector's server-side credential. Callers authenticate as on /v1/chat/completions.

const (
	mcpProtocol = "2025-06-18"
	// toolSep joins a connector name and its tool name. Connector names cannot contain it.
	toolSep = "__"
	// How long a connector's tool list is reused before it is asked again.
	toolCacheTTL = 60 * time.Second
)

var mcpProtocols = []string{"2025-06-18", "2025-03-26", "2024-11-05"}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("%s (%d)", e.Message, e.Code) }

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// toolCache holds each connector's tools; an entry is valid for the connector as last updated.
type toolCache struct {
	mu      sync.Mutex
	entries map[string]toolEntry
}

type toolEntry struct {
	updated time.Time
	at      time.Time
	tools   []map[string]any
}

// exposedName is the name a client sees: <connector>__<tool>, with characters outside
// [A-Za-z0-9_-] replaced by "_", as most LLM tool APIs require.
func exposedName(connector, tool string) string {
	var b strings.Builder
	for _, c := range tool {
		if c < 128 && (c == '_' || c == '-' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b.WriteRune(c)
		} else {
			b.WriteByte('_')
		}
	}
	return connector + toolSep + b.String()
}

// mcpDenied applies a company deny rule mcp(<pattern>) the way Ant Code does: "*" denies
// everything, "rag" a whole connector, "rag__search" one tool.
func mcpDenied(rules []string, name string) bool {
	for _, r := range rules {
		r = strings.TrimSpace(r)
		if !strings.HasPrefix(r, "mcp(") || !strings.HasSuffix(r, ")") {
			continue
		}
		p := strings.TrimPrefix(strings.TrimSpace(r[4:len(r)-1]), "mcp__")
		if p == "*" || name == p || strings.HasPrefix(name, p+toolSep) {
			return true
		}
	}
	return false
}

func (g *Gateway) MCP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeError(w, 405, "method_not_allowed", "POST JSON-RPC messages; this server has no event stream")
		return
	}
	ctx := r.Context()
	k, e := g.findKey(ctx, token(r))
	if e != nil {
		status, code, message := authFailure(e)
		writeError(w, status, code, message)
		return
	}
	body, e := io.ReadAll(io.LimitReader(r.Body, g.Config.MaxRequestBytes+1))
	if e != nil || int64(len(body)) > g.Config.MaxRequestBytes {
		writeError(w, 413, "request_too_large", "The MCP message is too large")
		return
	}
	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" || req.Method == "" {
		writeRPC(w, rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{-32600, "expected one JSON-RPC 2.0 request"}})
		return
	}
	if len(req.ID) == 0 { // a notification, such as notifications/initialized
		w.WriteHeader(http.StatusAccepted)
		return
	}
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := mcpProtocol
		if slices.Contains(mcpProtocols, p.ProtocolVersion) {
			version = p.ProtocolVersion
		}
		resp.Result = map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "ant-queen", "version": "1"},
			"instructions":    "Tools from the company's connectors, named <connector>__<tool>.",
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = g.mcpList(ctx, k)
	case "tools/call":
		result, err := g.mcpCall(ctx, w, k, req.Params, body)
		if err != nil {
			resp.Error = err
		} else {
			resp.Result = result
		}
		if err != nil && err.Code == 429 {
			return // already answered with HTTP 429
		}
	default:
		resp.Error = &rpcError{-32601, "method not found: " + req.Method}
	}
	writeRPC(w, resp)
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	b, _ := json.Marshal(resp)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

// usable lists the enabled connectors this key may call, minus those the company denies outright.
func (g *Gateway) usable(ctx context.Context, k store.Key) ([]store.Connector, []string, error) {
	s, e := g.Store.Settings(ctx)
	if e != nil {
		return nil, nil, e
	}
	all, e := g.Store.Connectors(ctx)
	if e != nil {
		return nil, nil, e
	}
	var out []store.Connector
	for _, c := range all {
		if c.Name == EmailConnector {
			continue // the built-in connector is offered separately, whatever is stored under its name
		}
		// A per_user connector needs a person: keys without an owner (service tokens, anonymous
		// API keys) have no account to act as.
		if c.Auth == store.ConnectorPerUser && k.Owner == nil {
			continue
		}
		if c.Enabled && slices.Contains(k.Connectors, c.Name) && !mcpDenied(s.Client.DenyRules, c.Name) {
			out = append(out, c)
		}
	}
	return out, s.Client.DenyRules, nil
}

// mcpList gathers tools from every usable connector in parallel. A connector that fails is left
// out, named in _meta, and logged; the others still answer.
func (g *Gateway) mcpList(ctx context.Context, k store.Key) map[string]any {
	rid := store.ID()
	record := store.Request{ID: rid, KeyID: &k.ID, Owner: k.Owner, Model: "mcp", Operation: "mcp.tools_list", State: "completed", Status: 200, UsageStatus: "not_started"}
	started := g.logStart(ctx, record, nil)
	tools := []map[string]any{}
	unavailable := []string{}
	connectors, deny, e := g.usable(ctx, k)
	if e != nil {
		record.State, record.Status, record.Error = "failed", 503, "connectors_unavailable"
		g.logFinish(started, record)
		return map[string]any{"tools": tools, "_meta": map[string]any{"ant-queen/unavailable": []string{"all connectors: settings unavailable"}}}
	}
	type result struct {
		name  string
		tools []map[string]any
		err   error
	}
	results := make([]result, len(connectors))
	var wg sync.WaitGroup
	for i, c := range connectors {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t, err := g.connectorTools(ctx, c, k)
			results[i] = result{c.Name, t, err}
		}()
	}
	wg.Wait()
	if g.emailOffered(ctx, k, deny) {
		tools = append(tools, g.emailTool(ctx))
	}
	needs := []map[string]string{}
	for _, res := range results {
		if errors.Is(res.err, errNotConnected) {
			// Offer one tool that hands the person a link, so the model can ask them to connect.
			link := g.connectURL(res.name, *k.Owner)
			needs = append(needs, map[string]string{"connector": res.name, "connect_url": link})
			if exposed := res.name + toolSep + connectTool; !mcpDenied(deny, exposed) {
				tools = append(tools, map[string]any{
					"name":        exposed,
					"description": "The user has not connected their " + res.name + " account, so its tools are unavailable. Call this to get a link the user must open to connect it, then show them the link.",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
				})
			}
			continue
		}
		if res.err != nil {
			slog.Warn("connector tools unavailable", "connector", res.name, "error", res.err)
			unavailable = append(unavailable, res.name)
			continue
		}
		seen := map[string]bool{}
		for _, t := range res.tools {
			name, _ := t["name"].(string)
			exposed := exposedName(res.name, name)
			if name == "" || seen[exposed] || mcpDenied(deny, exposed) {
				continue
			}
			seen[exposed] = true
			copied := make(map[string]any, len(t))
			for key, v := range t {
				copied[key] = v
			}
			copied["name"] = exposed
			tools = append(tools, copied)
		}
	}
	out := map[string]any{"tools": tools}
	meta := map[string]any{}
	if len(unavailable) > 0 {
		meta["ant-queen/unavailable"] = unavailable
		record.Error = "connector_unavailable"
	}
	if len(needs) > 0 {
		meta["ant-queen/needs_connection"] = needs
	}
	if len(meta) > 0 {
		out["_meta"] = meta
	}
	g.logFinish(started, record)
	return out
}

// connectorTools returns a connector's tools, from the cache while it is fresh. The cache is per
// connector, not per person: a per_user connector is expected to offer everyone the same tools
// and to enforce each person's permissions when a tool is called. errNotConnected when the
// connector is per_user and this person has not connected.
func (g *Gateway) connectorTools(ctx context.Context, c store.Connector, k store.Key) ([]map[string]any, error) {
	if c.Auth == store.ConnectorPerUser {
		if _, e := g.Store.ConnectorToken(ctx, c.Name, *k.Owner); errors.Is(e, store.ErrNotFound) {
			return nil, errNotConnected
		}
	}
	g.mcpTools.mu.Lock()
	if g.mcpTools.entries == nil {
		g.mcpTools.entries = map[string]toolEntry{}
	}
	cached, ok := g.mcpTools.entries[c.Name]
	g.mcpTools.mu.Unlock()
	if ok && cached.updated.Equal(c.UpdatedAt) && time.Since(cached.at) < toolCacheTTL {
		return cached.tools, nil
	}
	up, e := g.upstream(ctx, c, k)
	if e != nil {
		return nil, e
	}
	defer up.close()
	tools, e := up.listTools(ctx)
	if e != nil {
		return nil, e
	}
	g.mcpTools.mu.Lock()
	g.mcpTools.entries[c.Name] = toolEntry{updated: c.UpdatedAt, at: time.Now(), tools: tools}
	g.mcpTools.mu.Unlock()
	return tools, nil
}

// mcpCall forwards one tools/call. Refusals are JSON-RPC errors; a connector that fails or times
// out answers as a tool error (isError), so the model sees it and the session goes on.
func (g *Gateway) mcpCall(ctx context.Context, w http.ResponseWriter, k store.Key, params json.RawMessage, raw []byte) (any, *rpcError) {
	var p struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
	}
	if json.Unmarshal(params, &p) != nil || p.Name == "" {
		return nil, &rpcError{-32602, "tools/call needs a tool name"}
	}
	connector, _, ok := strings.Cut(p.Name, toolSep)
	if !ok {
		return nil, &rpcError{-32602, "unknown tool: " + p.Name}
	}
	rid := store.ID()
	w.Header().Set("X-Request-ID", rid)
	record := store.Request{ID: rid, KeyID: &k.ID, Owner: k.Owner, Model: p.Name, Provider: connector, Operation: "mcp.tools_call", State: "rejected", UsageStatus: "not_started"}
	settings, e := g.Store.Settings(ctx)
	if e != nil {
		return nil, &rpcError{-32603, "settings unavailable"}
	}
	var capture []byte
	if settings.ConnectorCapture {
		capture = raw
	}
	started := g.logStart(ctx, record, capture)
	refuse := func(status int, code string, err *rpcError) (any, *rpcError) {
		record.Status, record.Error = status, code
		g.logFinish(started, record)
		return nil, err
	}
	if connector == EmailConnector {
		return g.emailCall(ctx, w, k, p.Name, p.Arguments, settings.Client.DenyRules, record, started)
	}
	c, e := g.Store.Connector(ctx, connector)
	if e != nil || !c.Enabled || !slices.Contains(k.Connectors, connector) {
		// One answer for missing, disabled and not granted, so names cannot be probed.
		return refuse(403, "connector_not_allowed", &rpcError{-32602, "unknown tool or connector not available to you: " + p.Name})
	}
	if mcpDenied(settings.Client.DenyRules, p.Name) {
		return refuse(403, "denied_by_policy", &rpcError{-32602, "this tool is blocked by company policy: " + p.Name})
	}
	perUser := c.Auth == store.ConnectorPerUser
	if perUser && k.Owner == nil {
		return refuse(403, "connector_not_allowed", &rpcError{-32602, "unknown tool or connector not available to you: " + p.Name})
	}
	// connectText is the tool result that asks the person to connect (or reconnect) their account.
	connectText := func(code, why string) (any, *rpcError) {
		record.State, record.Status, record.Error = "completed", 200, code
		g.logFinish(started, record)
		text := why + " Open this link to connect your " + connector + " account, then try again: " + g.connectURL(connector, *k.Owner)
		return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": code != ""}, nil
	}
	if perUser && p.Name == connector+toolSep+connectTool {
		if t, e := g.Store.ConnectorToken(ctx, connector, *k.Owner); e == nil {
			record.State, record.Status = "completed", 200
			g.logFinish(started, record)
			return map[string]any{"content": []map[string]any{{"type": "text", "text": "The " + connector + " account " + t.Account + " is already connected."}}}, nil
		}
		return connectText("", "The "+connector+" account is not connected yet.")
	}
	release, e := g.Quota.Acquire(ctx, k.ID, rid, k.RPM, k.Concurrency, g.Config.Connectors.WithDefaults().Timeout*3)
	if e != nil {
		if errors.Is(e, quota.ErrLimit) {
			w.Header().Set("Retry-After", "60")
			writeError(w, 429, "rate_limit", "Rate or concurrency limit exceeded")
			record.Status, record.Error = 429, "rate_limit"
			g.logFinish(started, record)
			return nil, &rpcError{429, "rate limited"}
		}
		return refuse(503, "quota_unavailable", &rpcError{-32603, "quota service unavailable"})
	}
	defer release()
	tools, e := g.connectorTools(ctx, c, k)
	if errors.Is(e, errNotConnected) {
		return connectText("connector_not_connected", "This tool needs your own "+connector+" account, which is not connected.")
	}
	var upstreamName string
	if e == nil {
		for _, t := range tools {
			if n, _ := t["name"].(string); n != "" && exposedName(connector, n) == p.Name {
				upstreamName = n
				break
			}
		}
		if upstreamName == "" {
			return refuse(404, "unknown_tool", &rpcError{-32602, "unknown tool: " + p.Name})
		}
	}
	var result json.RawMessage
	if e == nil {
		var up *mcpUpstream
		if up, e = g.upstream(ctx, c, k); e == nil {
			result, e = up.call(ctx, "tools/call", map[string]any{"name": upstreamName, "arguments": p.Arguments})
			up.close()
		}
	}
	if errors.Is(e, errNotConnected) {
		return connectText("connector_not_connected", "Your "+connector+" connection has ended.")
	}
	var he *upstreamHTTPError
	if perUser && errors.As(e, &he) && he.status == http.StatusUnauthorized {
		// The person's token no longer works (revoked or expired at the provider): forget it.
		_ = g.Store.DeleteConnectorToken(ctx, connector, *k.Owner)
		return connectText("connector_unauthorized", connector+" no longer accepts your connection.")
	}
	if e != nil {
		// The connector answered with a JSON-RPC error: it works, but refused this call.
		message := "The connector " + connector + " did not answer. Try again later."
		record.State, record.Status, record.Error = "failed", 502, "connector_failed"
		var re *rpcError
		if errors.As(e, &re) {
			message = "The connector " + connector + " refused the call: " + re.Message
			record.State, record.Status, record.Error = "completed", 200, "tool_error"
		} else {
			slog.Warn("connector call failed", "connector", connector, "tool", p.Name, "error", e)
		}
		g.logFinish(started, record)
		return map[string]any{"content": []map[string]any{{"type": "text", "text": message}}, "isError": true}, nil
	}
	record.State, record.Status = "completed", 200
	var outcome struct {
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(result, &outcome) == nil && outcome.IsError {
		record.Error = "tool_error"
	}
	if settings.ConnectorCapture && started {
		if ce := g.Store.Capture(ctx, rid, "", "client_response", result); ce != nil {
			slog.Error("connector capture failed", "request_id", rid)
		}
	}
	g.logFinish(started, record)
	return result, nil
}

// logStart opens the request record (and its first capture, empty unless payload capture is on).
func (g *Gateway) logStart(ctx context.Context, r store.Request, body []byte) bool {
	if e := g.Store.Start(ctx, r, body, g.Config.Capture.RetentionDays); e != nil {
		slog.Error("mcp request logging failed", "request_id", r.ID, "error", e)
		return false
	}
	return true
}

func (g *Gateway) logFinish(started bool, r store.Request) {
	if !started {
		return
	}
	c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if e := g.Store.Finish(c, r); e != nil {
		slog.Error("mcp request finalization failed", "request_id", r.ID)
	}
}

// mcpUpstream is a short MCP client session with one connector.
type mcpUpstream struct {
	url, credential string
	// header carries the credential; empty means Authorization: Bearer.
	header  string
	client  *http.Client
	max     int64
	session string
	version string
	next    int
}

// upstreamHTTPError is a connector answering with an HTTP error status.
type upstreamHTTPError struct {
	status int
	method string
}

func (e *upstreamHTTPError) Error() string {
	return fmt.Sprintf("connector answered HTTP %d to %s", e.status, e.method)
}

// upstream opens a session with the connector as the caller: with the shared credential, or with
// the caller's own token for a per_user connector (errNotConnected when they have none).
func (g *Gateway) upstream(ctx context.Context, c store.Connector, k store.Key) (*mcpUpstream, error) {
	var cred string
	var e error
	if c.Auth == store.ConnectorPerUser {
		if k.Owner == nil {
			return nil, errNotConnected
		}
		if cred, e = g.userToken(ctx, c, *k.Owner); e != nil {
			if errors.Is(e, errNotConnected) {
				return nil, e
			}
			return nil, fmt.Errorf("connector token unavailable: %w", e)
		}
	} else if cred, e = g.Store.ConnectorCredential(ctx, c.Name); e != nil {
		return nil, errors.New("connector credential unavailable")
	}
	cfg := g.Config.Connectors.WithDefaults()
	u := &mcpUpstream{url: c.URL, credential: cred, client: g.connectorClient(), max: cfg.MaxResponseBytes}
	if c.Auth != store.ConnectorPerUser {
		u.header = c.AuthHeader
	}
	res, e := u.call(ctx, "initialize", map[string]any{
		"protocolVersion": mcpProtocol,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "ant-queen", "version": "1"},
	})
	if e != nil {
		return nil, e
	}
	var init struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(res, &init)
	u.version = init.ProtocolVersion
	if e = u.notify(ctx, "notifications/initialized"); e != nil {
		return nil, e
	}
	return u, nil
}

func (g *Gateway) connectorClient() *http.Client {
	g.mcpClientOnce.Do(func() {
		cfg := g.Config.Connectors.WithDefaults()
		g.mcpClient = NewConnectorNet(cfg).Client(cfg.Timeout)
	})
	return g.mcpClient
}

func (u *mcpUpstream) request(ctx context.Context, method string, body []byte) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, method, u.url, bytes.NewReader(body))
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if u.credential != "" {
		if u.header == "" {
			req.Header.Set("Authorization", "Bearer "+u.credential)
		} else {
			req.Header.Set(u.header, u.credential)
		}
	}
	if u.session != "" {
		req.Header.Set("Mcp-Session-Id", u.session)
	}
	if u.version != "" {
		req.Header.Set("MCP-Protocol-Version", u.version)
	}
	return u.client.Do(req)
}

func (u *mcpUpstream) notify(ctx context.Context, method string) error {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method})
	resp, e := u.request(ctx, http.MethodPost, b)
	if e != nil {
		return e
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode >= 300 {
		return &upstreamHTTPError{resp.StatusCode, method}
	}
	return nil
}

// call sends one JSON-RPC request and returns its result, read from a JSON body or an SSE stream.
func (u *mcpUpstream) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	u.next++
	id := u.next
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	resp, e := u.request(ctx, http.MethodPost, b)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		u.session = s
	}
	if resp.StatusCode >= 300 {
		return nil, &upstreamHTTPError{resp.StatusCode, method}
	}
	body := io.LimitReader(resp.Body, u.max+1)
	var msg json.RawMessage
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		if msg, e = readSSEResponse(body, id, u.max); e != nil {
			return nil, e
		}
	} else {
		all, e := io.ReadAll(body)
		if e != nil {
			return nil, e
		}
		if int64(len(all)) > u.max {
			return nil, errors.New("connector response is larger than connectors.max_response_bytes")
		}
		msg = all
	}
	var out struct {
		Result json.RawMessage `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if e = json.Unmarshal(msg, &out); e != nil {
		return nil, errors.New("connector sent invalid JSON-RPC")
	}
	if out.Error != nil {
		return nil, out.Error
	}
	return out.Result, nil
}

// readSSEResponse returns the JSON-RPC response with the given id from an SSE stream, skipping
// the server's own notifications and requests.
func readSSEResponse(r io.Reader, id int, max int64) (json.RawMessage, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), int(max)+1)
	var data strings.Builder
	var total int64
	flush := func() (json.RawMessage, bool) {
		defer data.Reset()
		if data.Len() == 0 {
			return nil, false
		}
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		raw := json.RawMessage(data.String())
		if json.Unmarshal(raw, &m) == nil && string(m.ID) == fmt.Sprint(id) {
			return raw, true
		}
		return nil, false
	}
	for sc.Scan() {
		line := sc.Text()
		total += int64(len(line)) + 1
		if total > max {
			return nil, errors.New("connector response is larger than connectors.max_response_bytes")
		}
		switch {
		case line == "":
			if m, ok := flush(); ok {
				return m, nil
			}
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
	if m, ok := flush(); ok {
		return m, nil
	}
	if e := sc.Err(); e != nil {
		if errors.Is(e, bufio.ErrTooLong) {
			return nil, errors.New("connector response is larger than connectors.max_response_bytes")
		}
		return nil, e
	}
	return nil, errors.New("connector stream ended without a response")
}

func (u *mcpUpstream) listTools(ctx context.Context) ([]map[string]any, error) {
	var tools []map[string]any
	cursor := ""
	for page := 0; page < 20; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		res, e := u.call(ctx, "tools/list", params)
		if e != nil {
			return nil, e
		}
		var out struct {
			Tools      []map[string]any `json:"tools"`
			NextCursor string           `json:"nextCursor"`
		}
		if e = json.Unmarshal(res, &out); e != nil {
			return nil, errors.New("connector sent an invalid tool list")
		}
		tools = append(tools, out.Tools...)
		if out.NextCursor == "" {
			break
		}
		cursor = out.NextCursor
	}
	return tools, nil
}

// close ends the connector session, best effort.
func (u *mcpUpstream) close() {
	if u.session == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if resp, e := u.request(ctx, http.MethodDelete, nil); e == nil {
		resp.Body.Close()
	}
}
