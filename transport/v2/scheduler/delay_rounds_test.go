package scheduler
import("testing";"time")

func TestRoundFeedbackReferenceAndPressure(t *testing.T){
 for _,base:=range []time.Duration{20*time.Millisecond,200*time.Millisecond}{
  var d delayRounds;now:=time.Unix(100,0);policy:=30*time.Millisecond
  for i:=range 8{
   r:=base+time.Duration(i%4)*time.Millisecond
   if x:=d.observe(now,now.Add(r),r,true,policy);x!=roundHold{t.Fatal(x)}
   now=now.Add(time.Second)
  }
  if !d.ready()||d.margin(policy)>policy{t.Fatal(d)}
  ref:=d.reference.quantile(50)
  for i:=range 4{
   r:=ref
   if i==0{r=ref+100*time.Millisecond}
   x:=d.observe(now,now.Add(r),r,true,policy)
   if i==3&&x!=roundHealthy{t.Fatal("one outlier cut",x)}
   now=now.Add(time.Second)
  }
  for i:=range 4{
   r:=ref+100*time.Millisecond
   x:=d.observe(now,now.Add(r),r,true,policy)
   if i==3&&x!=roundPressure{t.Fatal("persistent added delay ignored",x)}
   now=now.Add(time.Second)
  }
  if d.reference.quantile(50)!=ref{t.Fatal("loaded delay changed reference")}
  if x:=d.observe(now.Add(-2*time.Second),now,ref+time.Second,true,policy);x!=roundHold||d.samples!=0{t.Fatal("old sample reused",x)}
 }
}
func TestRoundFeedbackHardGateAndReset(t *testing.T){
 c,e:=NewController(Config{MaxQPS:30,PathQPS:10,MaxFlight:8,UpWireBPS:100000,DownWireBPS:100000,QueueTarget:30*time.Millisecond,MeasuredStartup:true,RoundFeedback:true,Paths:[]PathConfig{{Endpoint:"local",MTU:1232,MaxFlight:8}}})
 if e!=nil{t.Fatal(e)}
 now:=time.Unix(100,0)
 for i:=range 32{
  a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(i,e)}
  if e=c.Complete(a.ID,now.Add(80*time.Millisecond),Observation{Success:true,Useful:true,RTT:80*time.Millisecond});e!=nil{t.Fatal(e)}
  now=now.Add(time.Second)
 }
 s:=c.Snapshot(now);if s.Paths[0].FeedbackReferenceSamples!=8||s.Paths[0].Rate>10||s.Rate>30||s.InFlight!=0{t.Fatal(s)}
 c.NetworkChanged();s=c.Snapshot(now)
 if s.Paths[0].FeedbackReferenceSamples!=0||s.Paths[0].Capacity!=1{t.Fatal(s)}
}
