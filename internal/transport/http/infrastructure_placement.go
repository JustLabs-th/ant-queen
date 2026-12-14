package httptransport

import (
	"context"
	"net/http"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
	"ant-queen/internal/infrastructure/engines"
)

func placementModel(alias string,m config.Model) infrastructure.PlacementModel {
	return infrastructure.PlacementModel{Alias:alias,Model:m.Model,ContextWindowTokens:m.ContextWindowTokens,
		MaxInputTokens:m.MaxInputTokens,MaxOutputTokens:m.MaxOutputTokens,Quantization:m.Quantization}
}

func (a *Admin) infrastructurePlacementOptions(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	models,err:=a.Store.Models(r.Context())
	if err!=nil {http.Error(w,"model catalog unavailable",503);return}
	out:=map[string]infrastructure.PlacementModel{}
	for alias,m:=range models {out[alias]=placementModel(alias,m)}
	respond(w,struct{
		Models map[string]infrastructure.PlacementModel `json:"models"`
		Engines []engines.Descriptor `json:"engines"`
	}{out,engines.Registry()})
}

func readPlacementInventory(ctx context.Context) infrastructure.PlacementInventory {
	var v infrastructure.PlacementInventory
	if deploymentRead(ctx,"/placement-inventory",&v)!=nil || v.SchemaVersion!=1 || !v.Available ||
		v.Nodes==nil || len(v.Nodes)>infrastructure.PlacementNodeLimit || v.ObservedAt.IsZero() ||
		time.Since(v.ObservedAt) < -5*time.Second || time.Since(v.ObservedAt)>30*time.Second {
		return infrastructure.EmptyPlacementInventory()
	}
	devices:=0
	for _,n:=range v.Nodes {
		devices+=len(n.GPUs)
		if len(n.GPUs)>32 || devices>infrastructure.PlacementDeviceLimit {return infrastructure.EmptyPlacementInventory()}
	}
	return v
}

func (a *Admin) infrastructurePlacementPlan(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","no-store")
	var d infrastructure.PlacementDraft
	if infrastructure.DecodeNodeJSON(http.MaxBytesReader(w,r.Body,16<<10),&d)!=nil {
		http.Error(w,"invalid placement draft",400);return
	}
	if err:=infrastructure.ValidatePlacementDraft(d);err!=nil {http.Error(w,err.Error(),400);return}
	var model infrastructure.PlacementModel
	if d.Alias!="" {
		models,err:=a.Store.Models(r.Context())
		if err!=nil {http.Error(w,"model catalog unavailable",503);return}
		m,ok:=models[d.Alias]
		if !ok {http.Error(w,"model alias not found; refresh catalog",404);return}
		model=placementModel(d.Alias,m)
	}
	inventory:=readPlacementInventory(r.Context())
	report,err:=infrastructure.PlanPlacement(d,model,inventory,time.Now().UTC())
	if err!=nil {http.Error(w,err.Error(),400);return}
	respond(w,report)
}
