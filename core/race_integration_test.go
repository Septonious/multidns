package core

import (
 "context"
 "io"
 "sync"
 "testing"
 "time"

 "github.com/miekg/dns"
 "github.com/Septonious/multidns/transport/v2/wire"
)

type raceFixture struct{
 mu sync.Mutex
 armed bool
 dropN int
 target string
 seen map[string][]int
}
func(f *raceFixture)handler(s *Server,path int)dns.Handler{
 return dns.HandlerFunc(func(w dns.ResponseWriter,q *dns.Msg){
  if v2Kind(q)==v2DataLabel{
   name:=q.Question[0].Name
   f.mu.Lock()
   previous:=f.seen[name]
   packet,_:=v2Extract(q,s.Domain,v2DataLabel)
   if f.armed&&f.target==""&&len(previous)==0&&len(packet)>wire.Overhead{f.target=name}
   f.seen[name]=append(previous,path)
   drop:=name==f.target&&len(previous)<f.dropN
   f.mu.Unlock()
   if drop{return}
  }
  s.ServeDNS(w,q)
 })
}
func(f *raceFixture)observed()(string,[]int){
 f.mu.Lock();defer f.mu.Unlock()
 return f.target,append([]int(nil),f.seen[f.target]...)
}
func TestV2ResolverRaceRecovery(t *testing.T){
 for _,loss:=range []int{1,2}{
  name:="one-loser";if loss==2{name="both-lost"}
  t.Run(name,func(t *testing.T){
   s,e:=NewServer("t.test","local-fixture-key-0123456789");if e!=nil{t.Fatal(e)}
   ctx,cancel:=context.WithTimeout(context.Background(),15*time.Second);defer cancel()
   go s.Cleanup(ctx)
   f:=&raceFixture{dropN:loss,seen:map[string][]int{}}
   var endpoints []string
   for i:=range 4{endpoints=append(endpoints,testDNS(t,f.handler(s,i)))}
   p:=Profile{Domain:s.Domain,Key:s.Key,Groups:[]Group{{Resolvers:endpoints}},TimeoutMS:400,RaceResolvers:true}
   c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
   if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
   f.mu.Lock();f.armed=true;f.mu.Unlock()
   conn,e:=c.DialContext(ctx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)}
   defer conn.Close()
   conn.SetDeadline(time.Now().Add(5*time.Second))
   if _,e=conn.Write([]byte("race-check"));e!=nil{t.Fatal(e)}
   b:=make([]byte,10);if _,e=io.ReadFull(conn,b);e!=nil||string(b)!="race-check"{t.Fatal(string(b),e)}
   time.Sleep(500*time.Millisecond)
   target,paths:=f.observed()
   if target==""||len(paths)<2||paths[0]==paths[1]{t.Fatal("expected distinct initial pair",paths)}
   if loss==1{
    if len(paths)!=2{t.Fatal("successful pair retransmitted",paths)}
   }else{
    if len(paths)<3||len(paths)>4{t.Fatal("expected one bounded exact retransmission",paths)}
    if len(paths)==4&&((paths[0]==paths[2]&&paths[1]==paths[3])||(paths[0]==paths[3]&&paths[1]==paths[2])){t.Fatal("failed pair repeated",paths)}
    if c.Stats().PacketRetries==0{t.Fatal("missing recovery accounting")}
   }
  })
 }
}
func TestV2BadKey(t *testing.T){
 p,_:=testProfile(t);p.Key="incorrect-local-fixture-key"
 ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
 c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 if e=c.Probe(ctx);e==nil{t.Fatal("wrong key authenticated")}
}
