package engines

import (
 "bytes"
 "context"
 "encoding/json"
 "errors"
 "io"
 "mime"
 "net/http"
)

const maxTokenizerResponse=16<<20
const MaxContextTokens=4194304

// Optional interface; no assumptions about engines without the verified
// vLLM chat-tokenization contract.
type ChatTokenizer interface {
 TokenizeChat(context.Context,TokenizeRequest)(Tokenization,error)
}
type TokenizeMessage struct {
 Role string `json:"role"`
 Content string `json:"content"`
}
type TokenizeRequest struct {
 Model string `json:"model"`
 Messages []TokenizeMessage `json:"messages"`
 AddGenerationPrompt bool `json:"add_generation_prompt"`
 AddSpecialTokens bool `json:"add_special_tokens"`
 ReturnTokenStrings bool `json:"return_token_strs"`
}
type Tokenization struct { Count, MaxModelLen int }

func (a *httpAdapter) TokenizeChat(ctx context.Context, input TokenizeRequest)(Tokenization,error) {
 result,err:=a.tokenizeChat(ctx,input,false)
 return Tokenization{Count:result.Count,MaxModelLen:result.MaxModelLen},err
}

func (a *httpAdapter) FingerprintTokenize(ctx context.Context,input TokenizeRequest)(PromptFingerprint,error){
 return a.tokenizeChat(ctx,input,true)
}
func (a *httpAdapter) tokenizeChat(ctx context.Context,input TokenizeRequest,fingerprint bool)(PromptFingerprint,error){
 failed:=errors.New("tokenizer request failed or returned an invalid count")
 if a.kind!="vllm" {return PromptFingerprint{},errors.New("no verified chat tokenizer contract")}
 b,err:=json.Marshal(input)
 if err!=nil||len(b)>5<<20{return PromptFingerprint{},failed}
 body,err:=a.postPreflight(ctx,"/tokenize",b,maxTokenizerResponse)
 if err!=nil{return PromptFingerprint{},failed}
 // Never retain the actual token IDs, strings or response body in Fleet.
 var out struct { Count int `json:"count"`; MaxModelLen int `json:"max_model_len"`; Tokens json.RawMessage `json:"tokens"` }
 var ids []int
 if json.Unmarshal(body,&out)!=nil||out.Count<1||out.Count>MaxContextTokens||out.MaxModelLen<1||out.MaxModelLen>MaxContextTokens||bytes.Contains(out.Tokens,[]byte("null"))||json.Unmarshal(out.Tokens,&ids)!=nil||len(ids)!=out.Count{return PromptFingerprint{},failed}
 for _,id:=range ids{if id<0{return PromptFingerprint{},failed}}
 result:=PromptFingerprint{Count:out.Count,MaxModelLen:out.MaxModelLen}
 if fingerprint{result.Digest=promptDigest(ids,nil)}
 return result,nil
}


// postPreflight is used only with fixed adapter-owned routes. Never forward
// caller headers, follow redirects, or expose upstream response/errors.
func (a *httpAdapter) postPreflight(ctx context.Context,route string,b []byte,limit int64)([]byte,error){
 failed:=errors.New("engine preflight request failed")
 req,err:=http.NewRequestWithContext(ctx,http.MethodPost,a.origin+route,bytes.NewReader(b))
 if err!=nil{return nil,failed}
 req.Header.Set("Content-Type","application/json")
 req.Header.Set("Accept-Encoding","identity")
 if a.key!=""{req.Header.Set("Authorization","Bearer "+a.key)}
 client:=*a.client
 client.CheckRedirect=func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}
 res,err:=client.Do(req)
 if err!=nil{return nil,failed}
 defer res.Body.Close()
 media,_,_:=mime.ParseMediaType(res.Header.Get("Content-Type"))
 if res.StatusCode!=200||media!="application/json"{return nil,failed}
 body,err:=io.ReadAll(io.LimitReader(res.Body,limit+1))
 if err!=nil||int64(len(body))>limit{return nil,failed}
 return body,nil
}
