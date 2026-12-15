package engines

import (
 "context"
 "errors"
 "io"
 "net/http"
 "net/http/httptest"
 "net/url"
 "sync/atomic"
 "testing"
)

func TestRenderChatContract(t *testing.T){
 const rawBody=`{"model":"model","messages":[{"role":"user","content":"hi"}],"max_tokens":20}`
 var response atomic.Value
 response.Store(`{"model":"model","token_ids":[0,1,2],"sampling_params":{"max_tokens":20},"features":null}`)
 server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  raw,_:=io.ReadAll(r.Body)
  if r.URL.Path!="/v1/chat/completions/render"||r.Method!="POST"||r.Header.Get("Authorization")!="Bearer engine-key"||string(raw)!=rawBody{t.Error("render must use original payload and fixed authenticated endpoint")}
  w.Header().Set("Content-Type","application/json");_,_=io.WriteString(w,response.Load().(string))
 }));defer server.Close()
 origin,_:=url.Parse(server.URL)
 adapter,_:=New("vllm",origin,"engine-key",server.Client())
 renderer:=adapter.(ChatRenderer)
 in:=RenderRequest{Body:[]byte(rawBody),Model:"model",OutputTokens:20}
 if n,err:=renderer.RenderChat(context.Background(),in);err!=nil||n!=3{t.Fatal(n,err)}
 response.Store(`{"model":"model","token_ids":[1,2,3],"sampling_params":{"max_tokens":19}}`)
 if n,err:=renderer.RenderChat(context.Background(),in);!errors.Is(err,ErrRenderBudget)||n!=3{t.Fatal("clamped budget accepted",n,err)}
 for _,bad:=range []string{
  `{"model":"other","token_ids":[1],"sampling_params":{"max_tokens":20}}`,
  `{"model":"model","token_ids":[null],"sampling_params":{"max_tokens":20}}`,
  `{"model":"model","token_ids":[-1],"sampling_params":{"max_tokens":20}}`,
  `{"model":"model","token_ids":[],"sampling_params":{"max_tokens":20}}`,
  `{"model":"model","token_ids":[1],"sampling_params":{"max_tokens":21}}`,
  `{"model":"model","token_ids":[1]}`,
  `{"model":"model","token_ids":[1],"sampling_params":{"max_tokens":20},"features":{"mm_placeholders":{"image":[{"offset":0,"length":1}]}}}`,
 } {
  response.Store(bad)
  if _,err:=renderer.RenderChat(context.Background(),in);err==nil{t.Fatal("invalid render result accepted",bad)}
 }
 in.Images=2
 response.Store(`{"model":"model","token_ids":[0,1,2,3],"sampling_params":{"max_tokens":20},"features":{"mm_placeholders":{"image":[{"offset":0,"length":2},{"offset":2,"length":2}]}}}`)
 if n,err:=renderer.RenderChat(context.Background(),in);err!=nil||n!=4{t.Fatal("vision tokens must not be counted twice",n,err)}
 for _,bad:=range []string{
  `{"model":"model","token_ids":[1,2],"sampling_params":{"max_tokens":20}}`,
  `{"model":"model","token_ids":[1,2],"sampling_params":{"max_tokens":20},"features":{"mm_placeholders":{"image":[{"offset":0,"length":1}]}}}`,
  `{"model":"model","token_ids":[1,2],"sampling_params":{"max_tokens":20},"features":{"mm_placeholders":{"image":[{"offset":0,"length":2},{"offset":1,"length":1}]}}}`,
  `{"model":"model","token_ids":[1,2],"sampling_params":{"max_tokens":20},"features":{"mm_placeholders":{"image":[{"offset":0,"length":1},{"offset":2,"length":1}]}}}`,
 }{
  response.Store(bad);if _,err:=renderer.RenderChat(context.Background(),in);err==nil{t.Fatal("unverified vision rendering accepted",bad)}
 }
 adapter,_=New("sglang",origin,"engine-key",server.Client())
 if _,err:=adapter.(ChatRenderer).RenderChat(context.Background(),in);err==nil{t.Fatal("non-vLLM renderer accepted")}
}
func TestRenderChatNoRedirect(t *testing.T){
 other:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){t.Error("renderer followed redirect")}));defer other.Close()
 server:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){http.Redirect(w,r,other.URL,http.StatusTemporaryRedirect)}));defer server.Close()
 origin,_:=url.Parse(server.URL)
 a,_:=New("vllm",origin,"engine-key",server.Client())
 if _,err:=a.(ChatRenderer).RenderChat(context.Background(),RenderRequest{Body:[]byte("{}"),Model:"model",OutputTokens:1});err==nil{t.Fatal("redirect accepted")}
}
