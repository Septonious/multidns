package scheduler

import (
 "testing"
 "time"
)

func TestRC5DelayEvidenceBelongsToAdmissionEpoch(t *testing.T){
 c,e:=NewController(Config{MaxQPS:100,PathQPS:100,MaxFlight:16,UpWireBPS:1000000,DownWireBPS:1000000,QueueTarget:30*time.Millisecond,MeasuredStartup:true,Paths:[]PathConfig{{Endpoint:"local",MTU:1232,MaxFlight:16}}})
 if e!=nil{t.Fatal(e)}
 now:=time.Unix(100,0)
 p:=c.paths[0];p.rate=100;c.rate=100;p.minRTT=20*time.Millisecond;p.srtt=100*time.Millisecond
 a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
 b,_,e:=c.Try(now.Add(20*time.Millisecond),true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,now.Add(150*time.Millisecond),Observation{Success:true,RTT:150*time.Millisecond});e!=nil{t.Fatal(e)}
 rate:=p.rate
 if p.delayCuts!=1{t.Fatal(p.delayCuts)}
 if e=c.Complete(b.ID,now.Add(300*time.Millisecond),Observation{Success:true,RTT:280*time.Millisecond});e!=nil{t.Fatal(e)}
 if p.rate!=rate||p.delayCuts!=1||p.oldDelayEvidence!=1{t.Fatal("old admitted sample caused a new cut",p.rate,p.delayCuts,p.oldDelayEvidence)}
 later:=now.Add(2*time.Second)
 a,_,e=c.Try(later,true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,later.Add(150*time.Millisecond),Observation{Success:true,RTT:150*time.Millisecond});e!=nil{t.Fatal(e)}
 if p.delayCuts!=2||p.rate>=rate{t.Fatal("fresh pressure ignored",p.rate,p.delayCuts)}
}
func TestRC5LossDoesNotSelectTCP(t *testing.T){
 c:=startupController(t,true)
 now:=time.Unix(100,0)
 for range 4{
  a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
  if e=c.Complete(a.ID,now.Add(time.Second),Observation{});e!=nil{t.Fatal(e)}
  now=now.Add(10*time.Second)
 }
 if s:=c.Snapshot(now);s.Paths[0].Transport!="udp"||s.Paths[0].FallbackTransitions!=0||s.Paths[0].LossCuts==0{t.Fatal(s)}
}
