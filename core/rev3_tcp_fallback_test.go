package core

import (
 "context"
 "sync/atomic"
 "testing"
 "time"

 "github.com/miekg/dns"
)

func TestMatchedTruncation(t *testing.T){
 q,e:=v2Query(v3HelloLabel,[]byte{1,2,3},"t.fixture.test",1232);if e!=nil{t.Fatal(e)}
 r:=new(dns.Msg);r.SetReply(q);r.Truncated=true
 if !matchedTruncation(q,r){t.Fatal("valid TC rejected")}
 for _,edit:=range []func(*dns.Msg){
  func(m *dns.Msg){m.Question=nil},
  func(m *dns.Msg){m.Question[0].Name="unrelated.test."},
  func(m *dns.Msg){m.Question[0].Qtype=dns.TypeA},
  func(m *dns.Msg){m.Rcode=dns.RcodeRefused},
  func(m *dns.Msg){m.Response=false},
  func(m *dns.Msg){m.Truncated=false},
 }{m:=r.Copy();edit(m);if matchedTruncation(q,m){t.Fatal("invalid TC accepted",m)}}
}

func TestRev3UDPFirstTCPCompatibility(t *testing.T){
 for _,mode:=range []string{"auto","udp","tcp"}{
  t.Run(mode,func(t *testing.T){
   s,e:=NewServerWithUsers("t.fixture.test",rev3TestUsers);if e!=nil{t.Fatal(e)}
   ctx,cancel:=context.WithTimeout(context.Background(),12*time.Second);defer cancel()
   go s.Cleanup(ctx)
   var udp,tcp atomic.Uint64
   var truncate atomic.Bool;truncate.Store(true)
   ep:=dualDNS(t,dns.HandlerFunc(func(w dns.ResponseWriter,q *dns.Msg){
    if w.RemoteAddr().Network()=="udp"{
     udp.Add(1)
     if truncate.Load(){r:=new(dns.Msg);r.SetReply(q);r.Truncated=true;_ = w.WriteMsg(r);return}
    }else{tcp.Add(1)}
    s.ServeDNS(w,q)
   }))
   p:=rev3TestProfile(s.Domain,[]string{ep})
   p.ResolverSettings=map[string]ResolverSettings{ep:{Transport:mode}}
   c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
   probe,stop:=context.WithTimeout(ctx,4*time.Second)
   e=c.Probe(probe);stop()
   if mode=="udp"{
    if e==nil||udp.Load()==0||tcp.Load()!=0{t.Fatal("explicit UDP policy violated",e,udp.Load(),tcp.Load())}
    return
   }
   if e!=nil{t.Fatal(e)}
   if tcp.Load()==0||mode=="auto"&&udp.Load()==0||mode=="tcp"&&udp.Load()!=0{t.Fatal("wrong carrier",udp.Load(),tcp.Load())}
   snap:=c.controller.Snapshot(time.Now())
   if snap.Paths[0].Transport!="tcp"||mode=="auto"&&snap.Paths[0].FallbackTransitions!=1{t.Fatal(snap)}
   conn,e:=c.DialContext(ctx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)};defer conn.Close()
   _=conn.SetDeadline(time.Now().Add(5*time.Second))
   data:=[]byte("verified TCP DNS compatibility")
   if e=rev3Send(conn,data);e!=nil{t.Fatal(e)}
   if e=rev3Receive(conn,data);e!=nil{t.Fatal(e)}
   // Reevaluate UDP on a genuine network epoch change, not by opening
   // extra connections in parallel or by bypassing congestion controls.
   if mode=="auto"{
    truncate.Store(false)
    before:=udp.Load()
    c.ResetSockets()
    _=conn.SetDeadline(time.Now().Add(5*time.Second))
    if e=rev3Send(conn,data);e!=nil{t.Fatal(e)}
    if e=rev3Receive(conn,data);e!=nil{t.Fatal(e)}
    if udp.Load()<=before||c.controller.Snapshot(time.Now()).Paths[0].Transport!="udp"{t.Fatal("UDP priority not restored")}
   }
  })
 }
}
