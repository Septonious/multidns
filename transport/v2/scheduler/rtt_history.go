package scheduler

import (
 "slices"
 "time"
)

// A bounded rolling distribution of authenticated RTT samples. A lifetime
// minimum is useful as historical evidence, not as the current typical RTT.
// These measurements never override the operator's congestion guard.
type rttHistory struct {
 values [32]time.Duration
 count, next int
 ordered [32]time.Duration
 dirty bool
}
func(h *rttHistory)add(v time.Duration){
 if v<=0{return}
 h.values[h.next]=v
 h.dirty=true
 h.next=(h.next+1)%len(h.values)
 if h.count<len(h.values){h.count++}
}
func(h *rttHistory)quantile(p int)time.Duration{
 if h.count==0{return 0}
 if h.dirty{
  copy(h.ordered[:],h.values[:h.count])
  slices.Sort(h.ordered[:h.count])
  h.dirty=false
 }
 v:=h.ordered[:h.count]
 index:=max(0,(h.count*p+99)/100-1)
 return v[min(len(v)-1,index)]
}
func ms(d time.Duration)float64{return float64(d)/float64(time.Millisecond)}
