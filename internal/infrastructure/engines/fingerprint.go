package engines

import (
 "context"
 "crypto/sha256"
 "encoding/binary"
)

// PromptFingerprint is reserved for fixed synthetic compatibility probes.
// Do not expose digests or token IDs on management APIs or request traces.
type PromptFingerprint struct {
 Count int
 MaxModelLen int // zero for render (not reported by that API)
 Digest [32]byte
}
type ChatFingerprintProbe interface {
 FingerprintTokenize(context.Context,TokenizeRequest)(PromptFingerprint,error)
 FingerprintRender(context.Context,RenderRequest)(PromptFingerprint,error)
}

// Include lengths, ordered token IDs and the ordered image placeholder ranges.
// Fixed-width binary encoding prevents ambiguities in concatenated sequences.
func promptDigest(ids []int,spans [][2]int)(out [32]byte){
 h:=sha256.New()
 var b [8]byte
 add:=func(v int){binary.LittleEndian.PutUint64(b[:],uint64(v));_,_=h.Write(b[:])}
 add(len(ids))
 for _,id:=range ids{add(id)}
 add(len(spans))
 for _,span:=range spans{add(span[0]);add(span[1])}
 copy(out[:],h.Sum(nil))
 return out
}
