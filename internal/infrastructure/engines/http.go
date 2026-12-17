package engines

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

type httpAdapter struct {
	kind, origin, key string
	client *http.Client
	contract contract
}

func (a *httpAdapter) Name() string { return a.kind }

func (a *httpAdapter) get(ctx context.Context, route string, max int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.origin+route, nil)
	if err != nil { return nil, err }
	if a.key != "" { req.Header.Set("Authorization", "Bearer "+a.key) }
	res, err := a.client.Do(req)
	if err != nil { return nil, err }
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK { return nil, errors.New("engine probe failed") }
	b, err := io.ReadAll(io.LimitReader(res.Body, max+1))
	if err != nil || int64(len(b)) > max { return nil, errors.New("engine probe exceeded limit or failed") }
	return b, nil
}

func (a *httpAdapter) Health(ctx context.Context) error {
	_, err := a.get(ctx, "/health", 64<<10)
	return err
}

func (a *httpAdapter) Models(ctx context.Context) ([]string, error) {
	b, err := a.get(ctx, "/v1/models", 1<<20)
	if err != nil { return nil, err }
	var list struct { Data []struct { ID string `json:"id"` } `json:"data"` }
	if json.Unmarshal(b, &list) != nil || len(list.Data) > 1024 || (a.contract.singleModel && len(list.Data) != 1) {
		return nil, errors.New("invalid or unsupported model list")
	}
	ids := []string{}
	seen := map[string]bool{}
	for _, m := range list.Data {
		if m.ID != "" && len(m.ID) <= 512 && !seen[m.ID] {
			seen[m.ID] = true
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 { return nil, errors.New("no models discovered") }
	return ids, nil
}

func (a *httpAdapter) Metrics(ctx context.Context) (Metrics, error) {
	if a.contract.running == "" { return Metrics{}, errors.New("no verified metric contract") }
	// Lifecycle checks can call Metrics without a preceding discovery probe.
	if a.contract.singleModel {
		if _, err := a.Models(ctx); err != nil {
			return Metrics{}, err
		}
	}
	b, err := a.get(ctx, "/metrics", 2<<20)
	if err != nil { return Metrics{}, err }
	return Parse(a.kind, string(b))
}
