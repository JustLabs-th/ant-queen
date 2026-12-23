package httptransport

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Use the gateway client for the same address guards and redirect policy as Chat.
func (a *Admin) discoverProvider(client *http.Client) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Type    string `json:"type"`
			BaseURL string `json:"base_url"`
			Key     string `json:"api_key"`
		}
		if !decode(w, r, &in) {
			return
		}
		if !validProviderURL(in.BaseURL) || (in.Type != "openai" && in.Type != "anthropic") || strings.TrimSpace(in.Key) == "" {
			http.Error(w, "Check the protocol, base URL and API key.", 400)
			return
		}
		if !a.audit(w, r, "provider.discovery", in.Type) {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		discoverModels(ctx, w, client, in.Type, strings.TrimRight(in.BaseURL, "/"), in.Key)
	}
}

func discoverModels(ctx context.Context, w http.ResponseWriter, client *http.Client, kind, base, key string) {
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/models", nil)
	if err != nil {
		http.Error(w, "Check the base URL.", 400)
		return
	}
	if kind == "anthropic" {
		req.Header.Set("x-api-key", key)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := client.Do(req)
	if err != nil {
		http.Error(w, "Cannot connect. Check the URL and gateway network access.", 502)
		return
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401, 403:
		http.Error(w, "Access denied. Check the key and model listing permissions.", 502)
		return
	case 200:
	default:
		http.Error(w, "Cannot list models ("+http.StatusText(resp.StatusCode)+"). Check the base URL or save manually.", 502)
		return
	}
	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
		More bool `json:"has_more"`
	}
	const limit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit || json.Unmarshal(body, &result) != nil || result.Data == nil {
		http.Error(w, "Unexpected model list. Check the API path or save manually.", 502)
		return
	}
	ids := []string{}
	for _, m := range result.Data {
		if strings.TrimSpace(m.ID) != "" {
			ids = append(ids, m.ID)
		}
	}
	slices.Sort(ids)
	respond(w, map[string]any{"models": slices.Compact(ids), "more": result.More})
}
