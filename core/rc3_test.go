package core
import("testing";"time";"github.com/Septonious/multidns/transport/v2/scheduler")
func TestRC3Defaults(t *testing.T){
 p:=Profile{Domain:"fixture.test",Key:"test-fixture-key-0123456789",Groups:[]Group{{Resolvers:[]string{"127.0.0.1"}}}}
 if e:=p.Validate();e!=nil{t.Fatal(e)}
 if p.RaceResolvers||p.TimeoutMS!=2000||p.MaxQPS!=500||p.PathQPS!=40||p.LatencyTargetMS!=30||p.MaxFlight!=128{t.Fatal("unexpected defaults",p.TimeoutMS,p.MaxQPS,p.PathQPS)}
 p.TimeoutMS=1500;p.MaxQPS=20
 if e:=p.Validate();e!=nil||p.TimeoutMS!=1500||p.MaxQPS!=20{t.Fatal("explicit settings changed",e)}
}
func TestReliabilityDeadline(t *testing.T){
 a:=[]scheduler.Admission{{RTO:150*time.Millisecond},{RTO:300*time.Millisecond}}
 if d:=reliabilityDeadline(a,2*time.Second);d!=time.Second{t.Fatal(d)}
 a[1].RTO=2*time.Second
 if d:=reliabilityDeadline(a,2*time.Second);d!=4250*time.Millisecond{t.Fatal(d)}
 if d:=reliabilityDeadline(a,time.Second);d!=2250*time.Millisecond{t.Fatal(d)}
}
