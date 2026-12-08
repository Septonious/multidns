package core
import("context";"testing";"time";"github.com/Septonious/multidns/transport/v2/session";"github.com/miekg/dns")
func TestDiagnosticDoesNotAllocateSessions(t *testing.T){
 p,s:=testProfile(t)
 for range 200{
  now:=time.Now()
  h,e:=session.DiagnosticRequest(p.Key,p.Domain,now);if e!=nil{t.Fatal(e)}
  b,e:=session.DiagnosticReply(p.Key,p.Domain,h.Packet[:],now)
  if e!=nil||!session.VerifyDiagnostic(p.Key,p.Domain,h,b){t.Fatal(e)}
  if _,e=s.v2.hello(h.Packet[:],now);e==nil{t.Fatal("diagnostic accepted as handshake")}
 }
 ctx,cancel:=context.WithTimeout(context.Background(),4*time.Second);defer cancel()
 c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 for i:=0;i<3;i++{
  c.TestLatency(ctx,func(h ResolverHealth){if !h.Healthy{t.Errorf("diagnostic failed: %v",h)}})
 }
 s.v2.mu.Lock();n:=len(s.v2.sessions);s.v2.mu.Unlock()
 if n!=0{t.Fatal("diagnostics allocated sessions",n)}
 if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
 if c.Stats().RaceWidth!=1{t.Fatal("default race width")}
}
func TestDiagnosticWorksAtFullSessionCapacity(t *testing.T){
 p,s:=testProfile(t)
 now:=time.Now()
 for range v2MaxSessions{
  h,e:=session.NewHello(p.Key,p.Domain,session.MaxReceive,now);if e!=nil{t.Fatal(e)}
  if _,e=s.v2.hello(h.Packet[:],now);e!=nil{t.Fatal(e)}
 }
 ep:=p.Groups[0].Resolvers[0]
 c,e:=NewClient(p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 ctx,cancel:=context.WithTimeout(context.Background(),2*time.Second);defer cancel()
 if h:=c.Diagnostic(ctx,ep);!h.Healthy{t.Fatal(h)}
 s.v2.mu.Lock()
 s.v2.prune(now.Add(v2EmptySessionIdle+time.Second))
 n:=len(s.v2.sessions);s.v2.mu.Unlock()
 if n!=0{t.Fatal("empty sessions not reclaimed",n)}
}
func TestDiagnosticWrongKey(t *testing.T){
 p,s:=testProfile(t)
 p.Key="incorrect-fixture-key-012345"
 ep:=testDNS(t,dns.HandlerFunc(s.ServeDNS))
 c,e:=NewClient(p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 if h:=c.Diagnostic(context.Background(),ep);h.Healthy{t.Fatal("wrong key accepted")}
}

func TestInitialPathSamplesWithoutApplicationTraffic(t *testing.T){
 p,s:=testProfile(t)
 for range 6{p.Groups[0].Resolvers=append(p.Groups[0].Resolvers,testDNS(t,s))}
 ctx,cancel:=context.WithTimeout(context.Background(),4*time.Second);defer cancel()
 c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
 ticker:=time.NewTicker(20*time.Millisecond);defer ticker.Stop()
 for{
  all:=true
  for _,h:=range c.healthSnapshot(){if !h.Healthy{all=false}}
  if all{return}
  select{case <-ctx.Done():t.Fatal("some configured paths never sampled");case <-ticker.C:}
 }
}
