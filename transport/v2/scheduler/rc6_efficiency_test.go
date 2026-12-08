package scheduler

import (
 "fmt"
 "math/rand"
 "sort"
 "testing"
 "time"
)

func rc5Quantile(h *rttHistory,p int)time.Duration{
 if h.count==0{return 0}
 var samples [32]time.Duration
 copy(samples[:],h.values[:h.count])
 v:=samples[:h.count]
 sort.Slice(v,func(i,j int)bool{return v[i]<v[j]})
 index:=max(0,(h.count*p+99)/100-1)
 return v[min(len(v)-1,index)]
}
func TestRC6QuantileEquivalence(t *testing.T){
 r:=rand.New(rand.NewSource(42))
 var h rttHistory
 for i:=0;i<2000;i++{
  if i%137==0{h=rttHistory{}}
  h.add(time.Duration(r.Intn(1000))*time.Microsecond)
  for _,p:=range []int{0,5,50,95,99,100}{
   if got,want:=h.quantile(p),rc5Quantile(&h,p);got!=want{t.Fatal(i,p,got,want)}
  }
 }
}
func TestRC6StableOrderingEquivalence(t *testing.T){
 r:=rand.New(rand.NewSource(43))
 now:=time.Unix(100,0)
 for range 100{
  var storage [100]path
  a,b:=make([]*path,100),make([]*path,100)
  for i:=range storage{
   p:=&storage[i];p.rate=float64(1+r.Intn(8));p.flight=r.Intn(4);p.srtt=time.Duration(r.Intn(8))*time.Millisecond
   p.next=now.Add(time.Duration(r.Intn(4))*time.Millisecond);if r.Intn(3)>0{p.lastSample=now}
   a[i]=p;b[i]=p
  }
  sort.SliceStable(a,func(i,j int)bool{
   x,y:=a[i],a[j]
   if x.lastSample.IsZero()!=y.lastSample.IsZero(){return x.lastSample.IsZero()}
   if x.score()==y.score(){return x.next.Before(y.next)}
   return x.score()<y.score()
  })
  // Check comparison contract and stable order against RC5.
  sort.SliceStable(b,func(i,j int)bool{return compareReadyPaths(b[i],b[j])<0})
  for i:=range a{if a[i]!=b[i]{t.Fatal("order changed",i)}}
 }
}
var rc6DurationSink time.Duration
var rc6SnapshotSink ControllerSnapshot
func BenchmarkRC6RTTDistribution(b *testing.B){
 for _,mode:=range []string{"rc5","rc6"}{
  b.Run(mode,func(b *testing.B){
   var h rttHistory
   for i:=0;i<32;i++{h.add(time.Duration(1+(i*17)%47)*time.Millisecond)}
   b.ReportAllocs();b.ResetTimer()
   for i:=0;i<b.N;i++{
    h.add(time.Duration(1+(i*23)%97)*time.Millisecond)
    for _,q:=range []int{0,50,95,95}{if mode=="rc5"{rc6DurationSink=rc5Quantile(&h,q)}else{rc6DurationSink=h.quantile(q)}}
   }
  })
 }
}
func BenchmarkRC6Snapshot100(b *testing.B){
 cfg:=Config{MaxQPS:500,PathQPS:40,MaxFlight:128,UpWireBPS:200000,DownWireBPS:800000,QueueTarget:30*time.Millisecond,MeasuredStartup:true}
 for i:=0;i<100;i++{cfg.Paths=append(cfg.Paths,PathConfig{Endpoint:fmt.Sprint(i),MTU:1232,MaxFlight:32})}
 c,e:=NewController(cfg);if e!=nil{b.Fatal(e)}
 for _,p:=range c.paths{for i:=0;i<32;i++{p.recentRTT.add(time.Duration(i+30)*time.Millisecond)};p.srtt=45*time.Millisecond}
 now:=time.Unix(100,0)
 b.ReportAllocs();b.ResetTimer()
 for i:=0;i<b.N;i++{rc6SnapshotSink=c.Snapshot(now)}
}
