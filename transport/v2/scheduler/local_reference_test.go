package scheduler
import("testing";"time")
func TestLocalReferenceRejectsExternalEndpoints(t *testing.T){
 c:=Config{MaxQPS:30,PathQPS:10,MaxFlight:8,UpWireBPS:100000,DownWireBPS:100000,QueueTarget:30*time.Millisecond,MeasuredStartup:true,LocalReference:true,Paths:[]PathConfig{{Endpoint:"192.0.2.1:53",MTU:1232,MaxFlight:8}}}
 if _,e:=NewController(c);e==nil{t.Fatal("non-loopback experiment allowed")}
 c.Paths[0].Endpoint="127.0.0.1:53"
 g,e:=NewController(c);if e!=nil{t.Fatal(e)}
 p:=g.paths[0];p.minRTT=20*time.Millisecond
 for _,v:=range []int{20,55,80,40}{p.lowLoadRTT.add(time.Duration(v)*time.Millisecond)}
 if g.delayReference(p)!=80*time.Millisecond{t.Fatal("reference mismatch")}
 g.NetworkChanged();if p.lowLoadRTT.count!=0{t.Fatal("stale epoch")}
}
