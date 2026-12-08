package scheduler
import("testing";"time")
func TestAbandonedAttemptReleasesWithoutLossCut(t *testing.T){
 c:=testController(t);now:=time.Unix(100,0)
 a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,now.Add(time.Second),Observation{Abandoned:true});e!=nil{t.Fatal(e)}
 s:=c.Snapshot(now.Add(time.Second))
 if s.InFlight!=0||s.SharedCuts!=0{t.Fatal(s)}
 for _,p:=range s.Paths{if p.Endpoint==a.Endpoint&&(p.Abandoned!=1||p.Failures!=0||p.LossCuts!=0||p.SampleAgeMS!=-1){t.Fatal(p)}}
}
func TestStaleSampleStatus(t *testing.T){
 c:=testController(t);now:=time.Unix(100,0)
 a,_,e:=c.Try(now,true);if e!=nil{t.Fatal(e)}
 if e=c.Complete(a.ID,now.Add(50*time.Millisecond),Observation{Success:true,RTT:50*time.Millisecond});e!=nil{t.Fatal(e)}
 for _,p:=range c.Snapshot(now.Add(5*time.Second)).Paths{
  if p.Endpoint==a.Endpoint&&(p.State!="neutral"||p.Status!="Sample stale"||!p.Reachable||p.SampleAgeMS!=4950||p.LastRTTMS!=50){t.Fatal(p)}
 }
}
