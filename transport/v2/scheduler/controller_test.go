package scheduler

import (
	"errors"
	"testing"
	"time"
)

func testController(t *testing.T)*Controller{
	t.Helper()
	c,e:=NewController(Config{MaxQPS:100,PathQPS:30,MaxFlight:16,UpWireBPS:100000,DownWireBPS:1000000,
		QueueTarget:25*time.Millisecond,Paths:[]PathConfig{{Endpoint:"a",MTU:1232,MaxFlight:8},{Endpoint:"b",MTU:512,MaxFlight:8}}})
	if e!=nil{t.Fatal(e)};return c
}
func TestAdaptiveControllerHardGateAndStaleFeedback(t *testing.T){
	c:=testController(t);now:=time.Unix(100,0)
	a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
	if _,_,e=c.Try(now,false);!errors.Is(e,ErrBusy){t.Fatal(e)}
	c.NetworkChanged()
	if e=c.Complete(a.ID,now.Add(time.Second),Observation{Success:true,Useful:true,RTT:time.Second});e!=nil{t.Fatal(e)}
	s:=c.Snapshot(now.Add(time.Second))
	if s.InFlight!=0||s.Paths[0].RTTMS!=0||s.Paths[1].RTTMS!=0||s.Rate!=8{t.Fatal(s)}
	if e=c.Complete(a.ID,now,Observation{});!errors.Is(e,ErrLease){t.Fatal(e)}
}
func TestAdaptiveControllerCorrelatedBackoffAndNoEmptyGrowth(t *testing.T){
	c:=testController(t);now:=time.Unix(100,0)
	for i:=0;i<10;i++{
		a,_,e:=c.Try(now,true)
		if e==nil{c.Complete(a.ID,now.Add(50*time.Millisecond),Observation{Success:true,RTT:50*time.Millisecond})}
		now=now.Add(300*time.Millisecond)
	}
	if s:=c.Snapshot(now);s.Rate!=8{t.Fatal("empty replies raised rate",s.Rate)}
	for i:=0;i<20;i++{
		a,_,e:=c.Try(now,true)
		if e==nil{c.Complete(a.ID,now.Add(50*time.Millisecond),Observation{Success:true,Useful:true,RTT:50*time.Millisecond})}
		now=now.Add(300*time.Millisecond)
	}
	before:=c.Snapshot(now).Rate
	if before<=8||before>100{t.Fatal(before)}
	// Simulate synchronized delay on both paths within one feedback epoch.
	// Use a low RTT baseline for each path, then inject two high samples.
	c.mu.Lock()
	for _,p:=range c.paths{p.minRTT=50*time.Millisecond;p.srtt=50*time.Millisecond;p.next=time.Time{};p.cooldown=time.Time{}}
	c.next=time.Time{};c.mu.Unlock()
	a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
	now=now.Add(150*time.Millisecond)
	b,_,e:=c.Try(now,true)
	if e==nil&&a.Endpoint!=b.Endpoint{
		c.Complete(a.ID,now,Observation{Success:true,RTT:220*time.Millisecond})
		c.Complete(b.ID,now.Add(100*time.Millisecond),Observation{Success:true,RTT:220*time.Millisecond})
		if c.Snapshot(now).Rate>=before{t.Fatal("shared congestion did not reduce rate")}
	}else{
		c.Complete(a.ID,now,Observation{Success:true,RTT:220*time.Millisecond})
		if e==nil{c.Complete(b.ID,now,Observation{Success:true,RTT:220*time.Millisecond})}
	}
}
