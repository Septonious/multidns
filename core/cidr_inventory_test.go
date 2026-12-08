package core

import (
 "testing"
 "context"
 "sync/atomic"
 "time"
 "github.com/miekg/dns"
)

func TestCIDRInventoryDeduplication(t *testing.T){
 s:=InspectEndpointList("192.0.2.0/24\n192.0.2.0/25\n192.0.2.1:53\n2001:db8::/120\ninvalid")
 if s.UniqueAddresses!="512"||s.OverlappingAddresses!="129"||s.Invalid!=1{t.Fatal(s)}
 huge:=InspectEndpointList("::/0")
 if huge.UniqueAddresses!="340282366920938463463374607431768211456"{t.Fatal(huge)}
}
func TestCIDRInventoryPreflight(t *testing.T){
 p:=Profile{Domain:"t.test",Key:"fixture-key-0123456789",Groups:[]Group{{Resolvers:[]string{"127.0.0.1"}}}}
 o:=ScanOptions{Ranges:"192.0.2.0/24 198.51.100.0/24 203.0.113.0/24",Workers:4,TimeoutMS:1000,Profile:p,Checks:[]string{"NS"}}
 ranges,e:=prepareScan(&o);if e!=nil{t.Fatal(e)}
 if len(ranges)!=3{t.Fatal(ranges)}
 o.Ranges="198.18.0.0/19"
 if e:=ValidateScan(o);e!=nil{t.Fatal(e)}
 o.Ranges="198.18.0.0/16"
 if e:=ValidateScan(o);e==nil{t.Fatal("inventory exceeds budget")}
 o.Ranges="192.0.2.0/24";o.Checks=[]string{"NS","E2E"}
 if e:=ValidateScan(o);e==nil{t.Fatal("detailed diagnostics accepted CIDR")}
}
func TestNSInventoryOrdinaryDNSOnly(t *testing.T){
 var unexpected atomic.Int64
 ep:=dualDNS(t,dns.HandlerFunc(func(w dns.ResponseWriter,q *dns.Msg){
  r:=new(dns.Msg);r.SetReply(q)
  if len(q.Question)!=1{unexpected.Add(1);return}
  switch q.Question[0].Qtype {
  case dns.TypeNS:
   r.Answer=[]dns.RR{&dns.NS{Hdr:dns.RR_Header{Name:q.Question[0].Name,Rrtype:dns.TypeNS,Class:dns.ClassINET},Ns:"ns.fixture.test."}}
  case dns.TypeA:
   rr,_:=dns.NewRR("ns.fixture.test. 60 IN A 192.0.2.1");r.Answer=[]dns.RR{rr}
  default:unexpected.Add(1)
  }
  _=w.WriteMsg(r)
 }))
 p:=Profile{Domain:"fixture.test",Key:"fixture-key-0123456789",Groups:[]Group{{Resolvers:[]string{ep}}}}
 ctx,cancel:=context.WithTimeout(context.Background(),3*time.Second);defer cancel()
 var results []ScanResult
 e:=Scan(ctx,ScanOptions{Ranges:ep,Workers:1,TimeoutMS:500,Profile:p,NSZone:"fixture.test",Checks:[]string{"NS"}},nil,func(r ScanResult){results=append(results,r)})
 if e!=nil||len(results)!=1||!results[0].NS||results[0].Tunnel||unexpected.Load()!=0{t.Fatal(e,results,unexpected.Load())}
}
