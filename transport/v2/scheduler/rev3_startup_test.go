package scheduler

import (
 "testing"
 "time"
)

func startupController(t *testing.T, enabled bool)*Controller{
 t.Helper()
 c,e:=NewController(Config{MaxQPS:30,PathQPS:25,MaxFlight:16,UpWireBPS:100000,DownWireBPS:100000,QueueTarget:30*time.Millisecond,MeasuredStartup:enabled,Paths:[]PathConfig{{Endpoint:"local",MTU:1232,MaxFlight:8}}})
 if e!=nil{t.Fatal(e)};return c
}
func startupSample(t *testing.T,c *Controller,now time.Time,o Observation){
 t.Helper();a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,now.Add(o.RTT),o);e!=nil{t.Fatal(e)}
}
func TestRev3MeasuredStartupBoundedAndFaster(t *testing.T){
 legacy,fast:=startupController(t,false),startupController(t,true)
 now:=time.Unix(100,0)
 for range 4{
  for _,c:=range []*Controller{legacy,fast}{startupSample(t,c,now,Observation{Success:true,Useful:true,RTT:25*time.Millisecond})}
  now=now.Add(500*time.Millisecond)
 }
 a,b:=legacy.Snapshot(now),fast.Snapshot(now)
 if b.Rate<=a.Rate||b.Paths[0].Rate<=a.Paths[0].Rate{t.Fatal("no measured startup gain",a.Rate,b.Rate,a.Paths[0].Rate,b.Paths[0].Rate)}
 for range 30{
  startupSample(t,fast,now,Observation{Success:true,Useful:true,RTT:25*time.Millisecond});now=now.Add(500*time.Millisecond)
 }
 s:=fast.Snapshot(now)
 if s.Rate>30||s.Paths[0].Rate>25||s.InFlight!=0{t.Fatal("hard ceiling changed",s)}
}
func TestRev3EmptyFeedbackAndCongestionCloseFastStartup(t *testing.T){
 c:=startupController(t,true);now:=time.Unix(100,0)
 for range 4{startupSample(t,c,now,Observation{Success:true,RTT:25*time.Millisecond});now=now.Add(500*time.Millisecond)}
 if s:=c.Snapshot(now);s.Rate!=4||s.Paths[0].Rate!=4{t.Fatal("idle growth",s)}
 startupSample(t,c,now,Observation{Success:true,Useful:true,RTT:25*time.Millisecond});now=now.Add(500*time.Millisecond)
 startupSample(t,c,now,Observation{Success:true,Useful:true,RTT:120*time.Millisecond})
 if !c.startupDone||!c.paths[0].startupDone{t.Fatal("fresh congestion did not close fast startup")}
 c.NetworkChanged()
 if c.startupDone||c.paths[0].startupDone||c.rate!=4||c.paths[0].rate!=4{t.Fatal("new epoch failed to reset")}
}
