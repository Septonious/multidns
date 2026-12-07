package scheduler
import("testing";"time";"errors")
func TestRaceLeasesAndPairReorganization(t *testing.T){
 c,e:=NewController(Config{MaxQPS:100,PathQPS:30,MaxFlight:16,UpWireBPS:100000,DownWireBPS:1000000,QueueTarget:25*time.Millisecond,Paths:[]PathConfig{{Endpoint:"a",MTU:1232,MaxFlight:8},{Endpoint:"b",MTU:1232,MaxFlight:8},{Endpoint:"c",MTU:1232,MaxFlight:8},{Endpoint:"d",MTU:1232,MaxFlight:8}}})
 if e!=nil{t.Fatal(e)}
 now:=time.Unix(100,0)
 a,_,e:=c.TryRace(now,true,[2]string{});if e!=nil||len(a)!=2{t.Fatal(a,e)}
 if c.Snapshot(now).InFlight!=2{t.Fatal("physical accounting")}
 if _,_,e=c.TryRace(now,true,[2]string{});!errors.Is(e,ErrBusy){t.Fatal(e)}
 if e=c.Complete(a[0].ID,now.Add(time.Millisecond),Observation{Success:true,RTT:time.Millisecond});e!=nil{t.Fatal(e)}
 if c.Snapshot(now).InFlight!=1{t.Fatal("loser credit released prematurely")}
 if e=c.Complete(a[1].ID,now.Add(2*time.Millisecond),Observation{});e!=nil{t.Fatal(e)}
 c.PairFailed(now,a[0].Endpoint,a[1].Endpoint)
 next,_,e:=c.TryRace(now.Add(time.Second),true,[2]string{a[0].Endpoint,a[1].Endpoint});if e!=nil||len(next)!=2{t.Fatal(next,e)}
 if pairKey(next[0].Endpoint,next[1].Endpoint)==pairKey(a[0].Endpoint,a[1].Endpoint){t.Fatal("failed pair reused")}
}
