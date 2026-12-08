package core

import (
 "context"
 "encoding/json"
 "strings"
 "testing"
 "time"

 "github.com/miekg/dns"
)

func TestRC9RejectExternalLabEndpoints(t *testing.T){
 p:=rev3TestProfile(RC9LabDomain,[]string{"192.0.2.1:53"})
 if c,e:=NewClient(p,nil);e==nil{c.Close();t.Fatal("nonlocal resolver accepted")}
 if _,e:=NewServer(strings.ToUpper(RC9LabDomain),"legacy-credential-1234");e==nil{t.Fatal("legacy lab accepted")}
}
func TestRC9AuthenticatedRev1Engine(t *testing.T){
 ctx,cancel:=context.WithTimeout(context.Background(),25*time.Second);defer cancel()
 s,e:=NewServerWithUsers(RC9LabDomain,rev3TestUsers);if e!=nil{t.Fatal(e)}
 go s.Cleanup(ctx)
 ep:=testDNS(t,s)
 p:=rev3TestProfile(RC9LabDomain,[]string{ep})
 for _,bad:=range []Profile{
  func()Profile{q:=p;q.Key=rev3TestKey2;return q}(),
  func()Profile{q:=p;q.ClientID="12345679";return q}(),
 }{
  c,e:=NewClientContext(ctx,bad,nil);if e!=nil{t.Fatal(e)}
  probe,stop:=context.WithTimeout(ctx,350*time.Millisecond);e=c.Probe(probe);stop();c.Close()
  if e==nil{t.Fatal("wrong identity accepted")}
 }
 c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
 if c.lab==nil{t.Fatal("historical engine inactive")}
 if _,e=c.DialContext(ctx,"tcp","192.0.2.1:80");e==nil{t.Fatal("nonlocal destination accepted")}
 conn,e:=c.DialContext(ctx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)};defer conn.Close()
 _=conn.SetDeadline(time.Now().Add(8*time.Second))
 data:=[]byte("authenticated Rev1 operation inside the Rev3 envelope")
 if e=rev3Send(conn,data);e!=nil{t.Fatal(e)}
 if e=rev3Receive(conn,data);e!=nil{t.Fatal(e)}
 var stats map[string]any
 if e=json.Unmarshal([]byte(c.StatsJSON()),&stats);e!=nil||stats["transport_engine"]!="rev1-authenticated-loopback"{t.Fatal(stats,e)}
 s.v2.mu.Lock();defer s.v2.mu.Unlock()
 found:=false
 for _,v:=range s.v2.sessions{if v.identity.Valid()&&v.lab!=nil{found=true}}
 if !found{t.Fatal("no authenticated Rev1 server session")}
}

func TestRC9AuthenticatedTCP(t *testing.T){
 ctx,cancel:=context.WithTimeout(context.Background(),15*time.Second);defer cancel()
 s,e:=NewServerWithUsers(RC9LabDomain,rev3TestUsers);if e!=nil{t.Fatal(e)};go s.Cleanup(ctx)
 ep:=dualDNS(t,dns.HandlerFunc(s.ServeDNS))
 p:=rev3TestProfile(RC9LabDomain,[]string{ep})
 p.ResolverSettings=map[string]ResolverSettings{ep:{Transport:"tcp"}}
 c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
 conn,e:=c.DialContext(ctx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)};defer conn.Close()
 _=conn.SetDeadline(time.Now().Add(5*time.Second))
 data:=[]byte("TCP compatibility")
 if e=rev3Send(conn,data);e!=nil{t.Fatal(e)}
 if e=rev3Receive(conn,data);e!=nil{t.Fatal(e)}
}

