package scheduler

import (
 "testing"
 "time"
)

func TestSharedCongestionEvidenceConsumedOnce(t *testing.T){
 c:=testController(t)
 now:=time.Unix(100,0)
 c.rate=50
 for _,p:=range c.paths{p.lastSample=now;p.lastIssue=now}
 c.updateShared(now,Observation{})
 if c.sharedCuts!=1||c.rate!=35{t.Fatal(c.sharedCuts,c.rate)}
 for _,p:=range c.paths{p.lastSample=now.Add(250*time.Millisecond)}
 c.updateShared(now.Add(250*time.Millisecond),Observation{Success:true,Useful:true})
 if c.sharedCuts!=1||c.rate!=35{t.Fatal("old evidence cut or allowed growth",c.sharedCuts,c.rate)}
 for _,p:=range c.paths{p.lastIssue=now.Add(300*time.Millisecond);p.lastSample=p.lastIssue}
 c.updateShared(now.Add(300*time.Millisecond),Observation{})
 if c.sharedCuts!=2||c.rate>=35{t.Fatal("fresh congestion ignored",c.sharedCuts,c.rate)}
}

func TestHealthyReplyDoesNotRepeatHistoricalDelayCut(t *testing.T){
 c:=testController(t)
 now:=time.Unix(100,0)
 a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
 p:=c.byID[a.Endpoint]
 p.minRTT=20*time.Millisecond
 p.srtt=100*time.Millisecond
 p.rate=10
 p.lastIssue=now.Add(-time.Second)
 if e=c.Complete(a.ID,now.Add(50*time.Millisecond),Observation{Success:true,Useful:true,RTT:20*time.Millisecond});e!=nil{t.Fatal(e)}
 if p.delayCuts!=0||p.rate!=10||p.lastIssue!=now.Add(-time.Second){t.Fatal("healthy sample replayed historical delay",p.delayCuts,p.rate,p.lastIssue)}
 now=now.Add(time.Second)
 // Select the same path deterministically; do not mutate hard gate limits.
 for _,q:=range c.paths{if q!=p{q.cooldown=now.Add(time.Second)}}
 a,_,e=c.Try(now,true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,now.Add(100*time.Millisecond),Observation{Success:true,RTT:100*time.Millisecond});e!=nil{t.Fatal(e)}
 if p.delayCuts!=1||p.rate>=10{t.Fatal("fresh delay ignored",p.delayCuts,p.rate)}
}
