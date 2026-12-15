package engines

import (
 "context"
 "fmt"
 "net/http"
 "net/http/httptest"
 "net/url"
 "testing"
 "sync/atomic"
)

func TestTokenizeContract(t *testing.T) {
 var response atomic.Value
 response.Store(`{"count":2,"max_model_len":4096,"tokens":[0,3]}`)
 s:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
  if r.Method!="POST"||r.URL.Path!="/tokenize"||r.Header.Get("Authorization")!="Bearer key"{t.Error("wrong tokenizer contract");http.Error(w,"wrong",400);return}
  w.Header().Set("Content-Type","application/json");fmt.Fprint(w,response.Load().(string))
 }));defer s.Close()
 origin,_:=url.Parse(s.URL)
 raw,_:=New("vllm",origin,"key",s.Client())
 a:=raw.(ChatTokenizer)
 req:=TokenizeRequest{Model:"model",Messages:[]TokenizeMessage{{Role:"user",Content:"hi"}},AddGenerationPrompt:true}
 v,err:=a.TokenizeChat(context.Background(),req)
 if err!=nil||v.Count!=2||v.MaxModelLen!=4096{t.Fatal("valid count rejected",v,err)}
 for _,bad:=range []string{`{"count":2,"max_model_len":4096,"tokens":[0]}`,`{"count":-1,"max_model_len":4096,"tokens":[]}`,`{"count":1,"max_model_len":0,"tokens":[1]}`,`{"count":1,"max_model_len":4096,"tokens":[-1]}`,`{"count":1.5,"max_model_len":4096,"tokens":[1]}`,`{"count":1,"max_model_len":4096,"tokens":[null]}`}{
  response.Store(bad);if _,err:=a.TokenizeChat(context.Background(),req);err==nil{t.Fatal("malformed count accepted",bad)}
 }
 raw,_=New("sglang",origin,"key",s.Client())
 if _,err:=raw.(ChatTokenizer).TokenizeChat(context.Background(),req);err==nil{t.Fatal("unsupported engine tokenized")}
}
