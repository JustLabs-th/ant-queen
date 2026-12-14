package httptransport

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"ant-queen/internal/config"
	"ant-queen/internal/infrastructure"
)

func TestModelCenterCatalogExactAndUnknown(t *testing.T) {
	controller,_:=url.Parse("http://controller:9000")
	key:=strings.Repeat("r",32)
	inventory:=infrastructure.ModelInventory{Available:true,ObservedAt:time.Now(),SchemaVersion:1,
		Pools:[]infrastructure.PoolModelInventory{{Pool:"coding",Registered:2,Observed:1}},
		Models:[]infrastructure.ModelInventoryEntry{{Pool:"coding",Model:"exact",EligibleReplicas:1},{Pool:"coding",Model:"busy",EligibleReplicas:0}}}
	providers:=map[string]config.Provider{"pool":{Type:"openai",BaseURL:"http://controller:9000/pools/coding/v1",APIKey:key},
		"malformed":{Type:"openai",BaseURL:"http://controller:9000/pools/coding/v1?x=1",APIKey:"private-secret"},
		"direct":{Type:"openai",BaseURL:"http://private-engine:8000/v1"}}
	view:=map[string]map[string]any{"pool":{"configured":true,"source":"config"},"malformed":{"configured":true},"direct":{"configured":true,"engine_kind":"vllm"}}
	models:=map[string]config.Model{"exact":{Provider:"pool",Model:"exact"},"busy":{Provider:"pool",Model:"busy"},
		"wrong":{Provider:"pool",Model:"Exact"},"invalid":{Provider:"malformed",Model:"exact"},"direct":{Provider:"direct",Model:"model"}}
	check:=func(inventory infrastructure.ModelInventory,wantWrong string) {
		got:=modelCenterCatalog(inventory,controller,providers,view,models,key,true)
		want:=map[string]string{"exact":"eligible","busy":"not_eligible","wrong":wantWrong,"invalid":"invalid_provider","direct":"unverified"}
		for _,a:=range got.Aliases {if a.Status!=want[a.Name] {t.Fatalf("%s status %s want %s",a.Name,a.Status,want[a.Name])}}
		b,_:=json.Marshal(got)
		for _,secret:=range []string{key,"private-secret","private-engine","controller:9000"} {
			if strings.Contains(string(b),secret) {t.Fatal("credential or origin leaked")}
		}
	}
	check(inventory,"unknown")
	inventory.Pools[0].Observed=2
	check(inventory,"not_advertised")
	inventory.Truncated=true
	check(inventory,"unknown")
	inventory.Available=false
	got:=modelCenterCatalog(inventory,controller,providers,view,models,key,true)
	for _,a:=range got.Aliases {if a.Model.Provider=="pool" && a.Status!="unknown" {t.Fatal("offline pool rendered as available")}}
}
