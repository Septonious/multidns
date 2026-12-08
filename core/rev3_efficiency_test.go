package core

import (
 "encoding/base64"
 "strings"
 "testing"
 "time"

 "github.com/miekg/dns"
)

// Keep the RC2 implementation as an independent packing oracle. This verifies
// that the faster capacity calculation never relaxes DNS size or TXT limits.
func packedCapacityOracle(req *dns.Msg,mtu,txtLimit,rawLimit int)int{
 limit:=min(v2DNSLimit(req),mtu)-v2ResolverHeadroom
 lo,hi:=0,min(rawLimit,base64.RawStdEncoding.DecodedLen(min(v2MaxTXT,txtLimit)))
 for lo<hi{
  mid:=(lo+hi+1)/2
  b,e:=v2Reply(req,make([]byte,mid)).Pack()
  if e==nil&&len(b)<=limit&&base64.RawStdEncoding.EncodedLen(mid)<=txtLimit{lo=mid}else{hi=mid-1}
 }
 return lo
}

func TestReplyCapacityMatchesPackedOracle(t *testing.T){
 for _,domain:=range []string{"t.test","t.fixture.test",strings.Repeat("a",63)+"."+strings.Repeat("b",30)+".test"}{
  for _,label:=range []string{v2DataLabel,v3DataLabel}{
   for _,n:=range []int{1,32,64,96,128,160}{
    q,e:=v2Query(label,make([]byte,n),domain,1232);if e!=nil{continue}
    for _,edns:=range []int{0,512,896,1232}{
     req:=q.Copy()
     req.Extra=nil
     if edns!=0{req.SetEdns0(uint16(edns),false)}
     for _,mtu:=range []int{512,896,1232}{
      for _,txt:=range []int{64,254,255,256,510,511,765,1024}{
       for _,raw:=range []int{16,32,191,192,384,1000}{
        want:=packedCapacityOracle(req,mtu,txt,raw)
        got:=v2ReplyCapacity(req,mtu,txt,raw)
        if got!=want{t.Fatalf("capacity=%d want=%d domain=%s label=%s n=%d edns=%d mtu=%d txt=%d raw=%d",got,want,domain,label,n,edns,mtu,txt,raw)}
       }
      }
     }
    }
   }
  }
 }
}

func TestAdmissionWakeDelay(t *testing.T){
 now:=time.Unix(100,0);fallback:=20*time.Millisecond
 for _,c:=range []struct{offset,want time.Duration;precise bool}{
  {200*time.Microsecond,200*time.Microsecond,true},
  {200*time.Microsecond,time.Millisecond,false},
  {-time.Millisecond,50*time.Microsecond,true},
  {time.Second,fallback,true},
 }{
  if got:=admissionWakeDelay(now,now.Add(c.offset),fallback,c.precise);got!=c.want{t.Fatal(got,c.want)}
 }
 if got:=admissionWakeDelay(now,time.Time{},fallback,true);got!=fallback{t.Fatal(got)}
}

func BenchmarkReplyCapacity(b *testing.B){
 q,e:=v2Query(v3DataLabel,make([]byte,120),"t.fixture.test",1232);if e!=nil{b.Fatal(e)}
 b.Run("packed-oracle",func(b *testing.B){b.ReportAllocs();for range b.N{_ = packedCapacityOracle(q,1232,1024,1000)}})
 b.Run("arithmetic",func(b *testing.B){b.ReportAllocs();for range b.N{_ = v2ReplyCapacity(q,1232,1024,1000)}})
}
