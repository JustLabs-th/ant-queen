package infrastructure

import (
 "bytes"
 "encoding/base64"
 "encoding/json"
 "errors"
 "image"
 _ "image/jpeg"
 _ "image/png"
 "strings"

 "ant-queen/internal/provider"
)

// Extended render admission is a separate operator opt-in. The render and
// inference workers must be verified identical (model, template, parser,
// processor and engine revision); enabling this does not enable scale-out.
type RenderAdmissionConfig struct {
 SameRenderer bool `json:"same_renderer_and_processor"`
 AllowTools bool `json:"allow_tools"`
 AllowInlineImages bool `json:"allow_inline_images"`
}
const maxRenderImages=2
const maxRenderImageBytes=1<<20
const maxRenderImageSide=2048
const maxRenderImagePixels=4<<20

type renderInputSummary struct{ tools, images, calls int }

// Validate the already-built OpenAI provider payload, using the existing
// Queen request contract. No prompt fields are rebuilt or serialized again.
func validateRenderInput(body []byte,model string,config RenderAdmissionConfig)(renderInputSummary,error){
 bad:=errors.New("unsupported render workload")
 var summary renderInputSummary
 if !uniqueRenderJSON(json.NewDecoder(bytes.NewReader(body)),0){return summary,bad}
 req,err:=provider.Decode(body)
 if err!=nil||req.Model!=model||req.MaxTokens<1{return summary,bad}
 if len(req.Tools)>64{return summary,bad}
 summary.tools=len(req.Tools)
 toolNames:=map[string]bool{}
 for _,tool:=range req.Tools{if toolNames[tool.Function.Name]{return summary,bad};toolNames[tool.Function.Name]=true}
 if len(req.ToolChoice)>0 {
  if !config.AllowTools||len(req.Tools)==0||!validRenderToolChoice(req.ToolChoice,toolNames){return summary,bad}
 }
 if summary.tools>0&&!config.AllowTools{return summary,bad}
 // Check exact nested keys for media-bearing objects. Go's struct decoder
 // matches fields case-insensitively; vLLM's does not. Do not allow aliases
 // to conceal a remote URL from the existing provider validation.
 var raw struct{Messages []json.RawMessage `json:"messages"`}
 if json.Unmarshal(body,&raw)!=nil||len(raw.Messages)!=len(req.Messages){return summary,bad}
 pixels:=0
 for i,m:=range req.Messages {
  fields,ok:=renderObject(raw.Messages[i],"role","content","tool_calls","tool_call_id")
  if !ok{return summary,bad}
  if len(m.ToolCalls)>0||m.Role=="tool" {
   if !config.AllowTools{return summary,bad}
   summary.calls+=len(m.ToolCalls)
   if summary.calls>128{return summary,bad}
  }
  if m.Content==nil||m.Content.Parts==nil{continue}
  var parts []json.RawMessage
  if json.Unmarshal(fields["content"],&parts)!=nil||len(parts)!=len(m.Content.Parts){return summary,bad}
  for j,p:=range m.Content.Parts {
   fields,ok:=renderObject(parts[j],"type","text","image_url")
   if !ok{return summary,bad}
   if p.Type!="image_url"{continue}
   if !config.AllowInlineImages||p.ImageURL==nil{return summary,bad}
   if _,ok:=renderObject(fields["image_url"],"url","detail");!ok{return summary,bad}
   summary.images++
   if summary.images>maxRenderImages{return summary,bad}
   n,ok:=safeRenderImage(p.ImageURL.URL,p.ImageURL.Detail)
   if !ok||pixels+n>maxRenderImagePixels{return summary,bad}
   pixels+=n
  }
 }
 return summary,nil
}
func renderObject(raw json.RawMessage,keys ...string)(map[string]json.RawMessage,bool){
 var fields map[string]json.RawMessage
 if json.Unmarshal(raw,&fields)!=nil||fields==nil{return nil,false}
 for k:=range fields{
  ok:=false;for _,allowed:=range keys{if k==allowed{ok=true;break}}
  if !ok{return nil,false}
 }
 return fields,true
}
func validRenderToolChoice(raw json.RawMessage,names map[string]bool)bool{
 var s string
 if json.Unmarshal(raw,&s)==nil{return s=="auto"||s=="none"||s=="required"}
 o,ok:=renderObject(raw,"type","function")
 if !ok||json.Unmarshal(o["type"],&s)!=nil||s!="function"{return false}
 fn,ok:=renderObject(o["function"],"name")
 return ok&&json.Unmarshal(fn["name"],&s)==nil&&names[s]
}
func safeRenderImage(url,detail string)(int,bool){
 if detail!=""&&detail!="auto"&&detail!="low"&&detail!="high"{return 0,false}
 media,data,ok:=strings.Cut(url,",")
 if !ok||len(data)==0||len(data)>base64.StdEncoding.EncodedLen(maxRenderImageBytes){return 0,false}
 format:=""
 switch media{case "data:image/png;base64":format="png";case "data:image/jpeg;base64":format="jpeg";default:return 0,false}
 if strings.ContainsAny(data,"\r\n"){return 0,false}
 decoded,err:=base64.StdEncoding.Strict().DecodeString(data)
 if err!=nil||len(decoded)>maxRenderImageBytes{return 0,false}
 c,got,err:=image.DecodeConfig(bytes.NewReader(decoded))
 if err!=nil||got!=format||c.Width<1||c.Height<1||c.Width>maxRenderImageSide||c.Height>maxRenderImageSide{return 0,false}
 return c.Width*c.Height,true
}

// No duplicate nested keys or excessive nesting; parsing only, never copying
// schema contents, image bytes, or tool arguments into traces or logs.
func uniqueRenderJSON(d *json.Decoder,depth int)bool{
 if depth>48{return false}
 tok,err:=d.Token();if err!=nil{return false}
 delim,ok:=tok.(json.Delim);if !ok{return true}
 switch delim {
 case '{':
  seen:=map[string]bool{}
  for d.More(){k,err:=d.Token();key,ok:=k.(string);if err!=nil||!ok||seen[key]{return false};seen[key]=true;if !uniqueRenderJSON(d,depth+1){return false}}
 case '[':
  for d.More(){if !uniqueRenderJSON(d,depth+1){return false}}
 default:return false
 }
 _,err=d.Token();return err==nil
}
