package core

import(
 "context"
 "encoding/json"
 "fmt"
 "net"
 "os"
 "testing"
 "time"
 "bytes"
 "github.com/Septonious/multidns/transport/v3/identity"
 "github.com/miekg/dns"
)
const rev3TestKey="00112233445566778899aabbccddeeff"
const rev3TestKey2="102132435465768798a9bacbdcedfe0f"
const rev3TestUsers="{\"12345678\":\""+rev3TestKey+"\",\"87654321\":\""+rev3TestKey2+"\"}"

func rev3TestProfile(domain string, endpoints []string)Profile{
 return Profile{ProtocolVersion:3,ClientID:"12345678",Key:rev3TestKey,Domain:domain,Groups:[]Group{{Resolvers:endpoints}},TimeoutMS:1000}
}
func TestRev3FullRuntime(t *testing.T){
 s,e:=NewServerWithUsers("t.fixture.test",rev3TestUsers);if e!=nil{t.Fatal(e)}
 ctx,cancel:=context.WithTimeout(context.Background(),15*time.Second);defer cancel();go s.Cleanup(ctx)
 upstream:=testDNS(t,s);var counters rev3ForwardCounters
 ep:=rev3Forwarder(t,upstream,s.Domain,10*time.Millisecond,&counters)
 p:=rev3TestProfile(s.Domain,[]string{ep})
 for _,bad:=range []Profile{
  func()Profile{q:=p;q.Key=rev3TestKey2;return q}(),
  func()Profile{q:=p;q.ClientID="12345679";return q}(),
  func()Profile{q:=p;q.ProtocolVersion=2;return q}(),
 }{
  c,e:=NewClientContext(ctx,bad,nil);if e!=nil{t.Fatal(e)}
  probe,stop:=context.WithTimeout(ctx,350*time.Millisecond)
  e=c.Probe(probe);stop();c.Close();if e==nil{t.Fatal("invalid identity or downgrade accepted")}
 }
 for _,u:=range []struct{id,key string}{{"12345678",rev3TestKey},{"87654321",rev3TestKey2}}{
  p.ClientID,p.Key=u.id,u.key
  c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)}
  if h:=c.Diagnostic(ctx,ep);!h.Healthy{t.Fatal(h)}
  if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
  conn,e:=c.DialContext(ctx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)}
  if e=conn.SetDeadline(time.Now().Add(4*time.Second));e!=nil{t.Fatal(e)}
  payload:=[]byte("authenticated full application stream")
  if e=rev3Send(conn,payload);e!=nil{t.Fatal(e)}
  if e=rev3Receive(conn,payload);e!=nil{t.Fatal(e)}
  conn.Close();c.Close()
 }
 s.v2.mu.Lock();defer s.v2.mu.Unlock()
 users:=map[identity.UserID]bool{}
 for _,v:=range s.v2.sessions{if v.identity.Valid(){users[v.identity.User]=true}}
 if len(users)!=2||counters.queries.Load()==0{t.Fatal("missing authenticated user separation or forwarding")}
}
func TestRev3UserRegistry(t *testing.T){
 for _,bad:=range []string{"{}","[]","{\"12345678\":\"x\"}",rev3TestUsers+"{}", "{\"12345678\":\""+rev3TestKey+"\",\"12345678\":\""+rev3TestKey2+"\"}", "{\"12345678\":\""+rev3TestKey+"\",\"87654321\":\""+rev3TestKey+"\"}"}{
  if _,e:=NewServerWithUsers("t.test",bad);e==nil{t.Fatal("invalid registry accepted")}
 }
 many:=map[string]string{};for i:=0;i<11;i++{many[fmt.Sprint(10000000+i)]=fmt.Sprintf("%032x",i+1)}
 b,_:=json.Marshal(many);if _,e:=NewServerWithUsers("t.test",string(b));e==nil{t.Fatal("user limit")}
}
func TestRev3DNSRuntimeQualification(t *testing.T){
 if os.Getenv("MULTIDNS_REV3_QUALIFY")!="1"{t.Skip("controlled qualification")}
 for _,race:=range []bool{false,true}{
  t.Run(fmt.Sprintf("race=%v",race),func(t *testing.T){
   s,e:=NewServerWithUsers("t.fixture.test",rev3TestUsers);if e!=nil{t.Fatal(e)}
   ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second);defer cancel();go s.Cleanup(ctx)
   upstream:=testDNS(t,s);var counters rev3ForwardCounters;var endpoints []string
   for _,ms:=range []int{25,35,45,55}{endpoints=append(endpoints,rev3Forwarder(t,upstream,s.Domain,time.Duration(ms)*time.Millisecond,&counters))}
   p:=rev3TestProfile(s.Domain,endpoints);p.RaceResolvers=race
   c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
   if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
   for _,phase:=range []struct{name string; up,down int}{{"upload",8192,0},{"download",0,32768},{"duplex",8192,32768}}{
    t.Run(phase.name,func(t *testing.T){
     phaseCtx,stop:=context.WithTimeout(ctx,25*time.Second);defer stop()
     ping,e:=c.DialContext(phaseCtx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)};defer ping.Close()
     q0,r0,u0,d0:=counters.queries.Load(),counters.replies.Load(),counters.queryBytes.Load(),counters.replyBytes.Load()
     rev3Transfer(t,phaseCtx,c,ping,bytes.Repeat([]byte{0x69},phase.up),bytes.Repeat([]byte{0x93},phase.down))
     t.Logf("rev3_queries=%d replies=%d packed_query_bytes=%d packed_reply_bytes=%d",counters.queries.Load()-q0,counters.replies.Load()-r0,counters.queryBytes.Load()-u0,counters.replyBytes.Load()-d0)
    })
   }
   t.Logf("rev3_stats=%s",c.StatsJSON())
  })
 }
}
// The diagnostic does not allocate a session, and the scanner uses the same
// request/response authentication. Test only a fixed loopback endpoint.
func TestRev3ScannerDiagnostic(t *testing.T){
 s,e:=NewServerWithUsers("t.test",rev3TestUsers);if e!=nil{t.Fatal(e)}
 ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel();go s.Cleanup(ctx)
 ep:=testDNS(t,s);p:=rev3TestProfile(s.Domain,[]string{ep})
 _,responding,e:=probeScanEndpoint(ctx,p,&net.Dialer{},time.Second,"udp",ep)
 if e!=nil||!responding{t.Fatal("diagnostic",e)}
 s.v2.mu.Lock();defer s.v2.mu.Unlock();if len(s.v2.sessions)!=0{t.Fatal("diagnostic allocated a session")}
}
var _ dns.Handler=(*Server)(nil)
