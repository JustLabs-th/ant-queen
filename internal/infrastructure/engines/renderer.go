package engines

import (
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "sort"
)

// The vLLM scale-out Chat Completions render endpoint returns a GenerateRequest
// using the inference server's prompt preprocessing, not a separately
// approximated tokenizer. Only the token count leaves this adapter.
type ChatRenderer interface {
 RenderChat(context.Context, RenderRequest)(int,error)
}
type RenderRequest struct {
 Body []byte
 Model string
 OutputTokens int
 Images int
}
var ErrRenderBudget=errors.New("renderer could not honor the requested output budget")

const maxRenderResponse=16<<20

func (a *httpAdapter) RenderChat(ctx context.Context,in RenderRequest)(int,error){
 result,err:=a.renderChat(ctx,in,false)
 return result.Count,err
}
func (a *httpAdapter) FingerprintRender(ctx context.Context,in RenderRequest)(PromptFingerprint,error){
 return a.renderChat(ctx,in,true)
}
func (a *httpAdapter) renderChat(ctx context.Context,in RenderRequest,fingerprint bool)(PromptFingerprint,error){
 failed:=errors.New("renderer request failed or returned invalid metadata")
 if a.kind!="vllm"||len(in.Body)==0||len(in.Body)>4<<20||in.Model==""||in.OutputTokens<1||in.Images<0||in.Images>2{return PromptFingerprint{},failed}
 body,err:=a.postPreflight(ctx,"/v1/chat/completions/render",in.Body,maxRenderResponse)
 if err!=nil{return PromptFingerprint{},failed}
 type rangeInfo struct{ Offset *int `json:"offset"`; Length int `json:"length"` }
 var out struct {
  Model string `json:"model"`
  TokenIDs json.RawMessage `json:"token_ids"`
  Sampling struct{ MaxTokens int `json:"max_tokens"` } `json:"sampling_params"`
  Features *struct{ Placeholders map[string][]rangeInfo `json:"mm_placeholders"` } `json:"features"`
 }
 if json.Unmarshal(body,&out)!=nil||out.Model!=in.Model||out.Sampling.MaxTokens<1||out.Sampling.MaxTokens>in.OutputTokens{return PromptFingerprint{},failed}
 var ids []int
 if bytes.Contains(out.TokenIDs,[]byte("null"))||json.Unmarshal(out.TokenIDs,&ids)!=nil||len(ids)==0||len(ids)>MaxContextTokens{return PromptFingerprint{},failed}
 for _,id:=range ids{if id<0{return PromptFingerprint{},failed}}
 var imageSpans [][2]int
 if in.Images>0 {
  // The documented per-image placeholder ranges must be represented in
  // token_ids already. Never add a guessed vision-token estimate.
  if out.Features==nil||len(out.Features.Placeholders)!=1{return PromptFingerprint{},failed}
  spans:=out.Features.Placeholders["image"]
  if len(spans)!=in.Images{return PromptFingerprint{},failed}
  for _,span:=range spans{
   if span.Offset==nil||*span.Offset<0||span.Length<1||span.Length>len(ids)||*span.Offset>len(ids)-span.Length{return PromptFingerprint{},failed}
  }
  sort.Slice(spans,func(i,j int)bool{return *spans[i].Offset<*spans[j].Offset})
  for i:=1;i<len(spans);i++{if *spans[i].Offset<*spans[i-1].Offset+spans[i-1].Length{return PromptFingerprint{},failed}}
  if fingerprint{for _,span:=range spans{imageSpans=append(imageSpans,[2]int{*span.Offset,span.Length})}}
 }else if out.Features!=nil&&len(out.Features.Placeholders)>0{return PromptFingerprint{},failed}
 // The render server may cap generation against its actual model context;
 // don't silently admit a request using a smaller output budget.
 result:=PromptFingerprint{Count:len(ids)}
 if out.Sampling.MaxTokens<in.OutputTokens{return result,ErrRenderBudget}
 if fingerprint{result.Digest=promptDigest(ids,imageSpans)}
 return result,nil
}
