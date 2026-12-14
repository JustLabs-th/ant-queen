package config

import "testing"

func TestOptionalDeclaredModelMetadata(t *testing.T) {
	providers:=map[string]Provider{"local":{Type:"openai",BaseURL:"http://example.invalid/v1"}}
	m:=Model{Provider:"local",Model:"model",MaxInputTokens:1024,MaxOutputTokens:256}
	if err:=ValidateModel("old",m,providers);err!=nil {t.Fatal("old catalog incompatible",err)}
	m.ContextWindowTokens=1280
	m.Quantization="Q4_K_M"
	if err:=ValidateModel("valid",m,providers);err!=nil {t.Fatal(err)}
	for _,v:=range []struct{context int64;quant string}{{1279,"FP8"},{-1,""},{11000001,""},{1280,"FP8\nsecret"},{1280," FP8"}} {
		bad:=m;bad.ContextWindowTokens=v.context;bad.Quantization=v.quant
		if ValidateModel("bad",bad,providers)==nil {t.Fatalf("invalid metadata accepted: %+v",v)}
	}
}
