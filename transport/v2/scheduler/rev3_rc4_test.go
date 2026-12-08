package scheduler

import (
 "testing"
 "time"
)

func TestRC4RecentRTTDistribution(t *testing.T){
 var h rttHistory
 for range 32{h.add(20*time.Millisecond)}
 for range 32{h.add(180*time.Millisecond)}
 if h.count!=32||h.quantile(0)!=180*time.Millisecond||h.quantile(50)!=180*time.Millisecond||h.quantile(95)!=180*time.Millisecond{t.Fatal(h)}
 h.add(400*time.Millisecond)
 if h.quantile(50)!=180*time.Millisecond||h.quantile(100)!=400*time.Millisecond{t.Fatal(h)}
}
func TestRC4HighRTTColdDeadlineAndEpoch(t *testing.T){
 c,e:=NewController(Config{MaxQPS:30,PathQPS:10,MaxFlight:8,UpWireBPS:100000,DownWireBPS:100000,QueueTarget:30*time.Millisecond,ExchangeTimeout:1200*time.Millisecond,MeasuredStartup:true,Paths:[]PathConfig{{Endpoint:"local",MTU:1232,MaxFlight:8}}})
 if e!=nil{t.Fatal(e)}
 now:=time.Unix(100,0)
 a,_,e:=c.Try(now,true);if e!=nil||a.RTO!=1200*time.Millisecond{t.Fatal(a,e)}
 if e=c.Complete(a.ID,now.Add(600*time.Millisecond),Observation{Success:true,Useful:true,RTT:600*time.Millisecond});e!=nil{t.Fatal(e)}
 p:=c.Snapshot(now.Add(time.Second)).Paths[0]
 if p.RecentRTTMedianMS!=600||p.RTOms!=1200||p.DelayCuts!=0||p.SuccessAgeMS!=400{t.Fatal(p)}
 c.NetworkChanged()
 p=c.Snapshot(now.Add(time.Second)).Paths[0]
 if p.RTTObservations!=0||p.SuccessAgeMS!=-1||p.RTOms!=1200{t.Fatal(p)}
}
func TestRC4FloorEventsAndEffectiveRate(t *testing.T){
 c:=startupController(t,true)
 now:=time.Unix(100,0)
 p:=c.paths[0];p.rate=1;p.minRTT=20*time.Millisecond;p.srtt=100*time.Millisecond;c.rate=30
 a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,now.Add(100*time.Millisecond),Observation{Success:true,RTT:100*time.Millisecond});e!=nil{t.Fatal(e)}
 s:=c.Snapshot(now.Add(100*time.Millisecond))
 if s.Paths[0].DelayCuts!=0||s.Paths[0].AtFloorDelay!=1||s.EffectiveRateUpperBound!=1||s.PathsAtFloor!=1{t.Fatal(s)}
}
