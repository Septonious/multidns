package core

import(
 "fmt"
 "strings"
 "testing"
 "time"
 "github.com/Septonious/multidns/transport/v2/session"
)

func TestOfflineLargeListInventory(t *testing.T){
 var b strings.Builder
 for i:=0;i<2000;i++{fmt.Fprintf(&b,"192.0.%d.%d\n",i/256,i%256)}
 b.WriteString("192.0.0.0:53\nnot-an-address\n")
 s:=InspectEndpointList(b.String())
 if s.Entries!=2002||s.Unique!=2000||s.Duplicates!=1||s.Invalid!=1{t.Fatal(s)}
}
func TestScanPreflightKeepsLiveBounds(t *testing.T){
 p:=Profile{Domain:"t.test",Key:"fixture-key-0123456789",Groups:[]Group{{Resolvers:[]string{"127.0.0.1"}}}}
 o:=ScanOptions{Ranges:"127.0.0.1",Workers:4,TimeoutMS:1000,Profile:p,Checks:[]string{"E2E"}}
 if e:=ValidateScan(o);e!=nil{t.Fatal(e)}
 o.Workers=1000
 if ValidateScan(o)==nil{t.Fatal("unbounded live workers")}
 o.Workers=4;o.Ranges=strings.Repeat("127.0.0.1\n",101)
 if e:=ValidateScan(o);e!=nil{t.Fatal("duplicate list incorrectly rejected",e)}
 var b strings.Builder
 for i:=0;i<101;i++{fmt.Fprintf(&b,"192.0.2.%d\n",i)}
 o.Ranges=b.String()
 if n,e:=ScanTotal(o);e!=nil||n!=101{t.Fatal("E2E endpoint list rejected",n,e)}
}
func TestHelloReplayCannotReuseReassignedSlot(t *testing.T){
 p,s:=testProfile(t)
 now:=time.Now()
 h,e:=session.NewHello(p.Key,p.Domain,session.MaxReceive,now);if e!=nil{t.Fatal(e)}
 if _,e=s.v2.hello(h.Packet[:],now);e!=nil{t.Fatal(e)}
 s.v2.mu.Lock()
 r:=s.v2.hellos[h.Nonce]
 old:=s.v2.sessions[r.slot];old.close();delete(s.v2.sessions,r.slot)
 s.v2.nextSlot=r.slot-1
 s.v2.mu.Unlock()
 h2,e:=session.NewHello(p.Key,p.Domain,session.MaxReceive,now);if e!=nil{t.Fatal(e)}
 if _,e=s.v2.hello(h2.Packet[:],now);e!=nil{t.Fatal(e)}
 if _,e=s.v2.hello(h.Packet[:],now);e==nil{t.Fatal("stale hello replay accepted")}
}
