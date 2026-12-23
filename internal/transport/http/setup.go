package httptransport

import (
	"github.com/go-chi/chi/v5"
	"net/http"
)

func (a *Admin) SetupStatus(w http.ResponseWriter, r *http.Request) {
	var policy, key, chat bool
	err := a.Store.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM policies),
 EXISTS(SELECT 1 FROM api_keys WHERE revoked_at IS NULL AND prefix<>'sso'),
 EXISTS(SELECT 1 FROM requests WHERE operation='chat.completion' AND state='completed')`).Scan(&policy, &key, &chat)
	if err != nil {
		http.Error(w, "Setup status unavailable", 503)
		return
	}
	respond(w, map[string]bool{"policy": policy, "key": key, "chat": chat})
}

// Only complete missing rates. Do not overwrite a concurrent edit or a remapped alias.
func (a *Admin) ModelPricing(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	var in struct {
		Provider string  `json:"provider"`
		Model    string  `json:"model"`
		Free     bool    `json:"free"`
		Input    float64 `json:"input_usd_per_million"`
		Output   float64 `json:"output_usd_per_million"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Input < 0 || in.Output < 0 || in.Input > 1000000 || in.Output > 1000000 || in.Free != (in.Input == 0 && in.Output == 0) {
		http.Error(w, "Enter a positive rate or explicitly confirm free usage.", 400)
		return
	}
	if !a.audit(w, r, "model.pricing", name) {
		return
	}
	tag, err := a.Store.DB.Exec(r.Context(), `UPDATE model_aliases SET updated_at=now(),
 config=config||jsonb_build_object('free',$4::boolean,'input_usd_per_million',$5::float8,'output_usd_per_million',$6::float8)
 WHERE name=$1 AND config->>'provider'=$2 AND config->>'model'=$3
 AND NOT coalesce((config->>'free')::boolean,false)
 AND coalesce((config->>'input_usd_per_million')::float8,0)=0
 AND coalesce((config->>'output_usd_per_million')::float8,0)=0`, name, in.Provider, in.Model, in.Free, in.Input, in.Output)
	if err != nil {
		http.Error(w, "Pricing update failed.", 503)
		return
	}
	if tag.RowsAffected() != 1 {
		http.Error(w, "The model or its pricing changed. Refresh before editing.", 409)
		return
	}
	w.WriteHeader(204)
}
