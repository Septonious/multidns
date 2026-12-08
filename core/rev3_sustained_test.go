package core

import (
 "bytes"
 "context"
 "encoding/binary"
 "fmt"
 "io"
 "net"
 "os"
 "sort"
 "strconv"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"

 reference "github.com/Septonious/multidns/internal/rev1reference"
 "github.com/miekg/dns"
)

const sustainedRecordSize=1024

type sustainedFixture struct {
 start,end atomic.Int64
 queries,replies,queryBytes,replyBytes atomic.Uint64
 paths [50]atomic.Uint64
 stage atomic.Int32
 serial atomic.Uint64
 network string
 queueMu sync.Mutex
 serviceNext time.Time
 queueDrops,queueMaxNS atomic.Uint64
 drops,postReplies atomic.Uint64
}

func (f *sustainedFixture) within(at time.Time)bool{
 n:=at.UnixNano();return n>=f.start.Load()&&n<f.end.Load()
}
func (f *sustainedFixture) forward(t *testing.T,upstream,domain string,path int,delay time.Duration)string{
 t.Helper()
 return testDNS(t,dns.HandlerFunc(func(w dns.ResponseWriter,q *dns.Msg){
  if q.Response||q.Opcode!=dns.OpcodeQuery||len(q.Question)!=1||
   q.Question[0].Qclass!=dns.ClassINET||q.Question[0].Qtype!=dns.TypeTXT||
   !strings.HasSuffix(strings.ToLower(q.Question[0].Name),"."+domain+"."){
   r:=new(dns.Msg);r.SetRcode(q,dns.RcodeRefused);_ = w.WriteMsg(r);return
  }
  if f.within(time.Now()){
   f.queries.Add(1);f.paths[path].Add(1)
   if b,e:=q.Pack();e==nil{f.queryBytes.Add(uint64(len(b)+64))}
  }
  if path==0&&f.stage.Load()==1{f.drops.Add(1);return}
  d:=delay
  seq:=f.serial.Add(1)
  switch f.network{
  case "variable":
   d+=time.Duration((seq*17+uint64(path)*13)%65)*time.Millisecond
   if f.within(time.Now())&&time.Since(time.Unix(0,f.start.Load()))>7*time.Second{d+=45*time.Millisecond}
  case "high-rtt": d+=100*time.Millisecond+time.Duration((seq*11)%45)*time.Millisecond
  case "narrow": d+=30*time.Millisecond
  case "queue": d+=time.Duration((seq*17+uint64(path)*13)%25)*time.Millisecond
  }
  time.Sleep(d)
  if f.network=="queue"{
   // One explicitly bounded shared local service, not a proxy for an external resolver.
   f.queueMu.Lock()
   now:=time.Now();start:=f.serviceNext;if start.Before(now){start=now}
   wait:=start.Sub(now)
   if wait>80*time.Millisecond{f.queueMu.Unlock();f.queueDrops.Add(1);return}
   f.serviceNext=start.Add(8*time.Millisecond);f.queueMu.Unlock()
   for prior:=f.queueMaxNS.Load();uint64(wait)>prior&&!f.queueMaxNS.CompareAndSwap(prior,uint64(wait));prior=f.queueMaxNS.Load(){}
   time.Sleep(wait+8*time.Millisecond)
  }
  c:=&dns.Client{Net:"udp",UDPSize:1232,Timeout:time.Second}
  r,_,e:=c.Exchange(q.Copy(),upstream)
  if e!=nil||r==nil{return}
  r.Authoritative=false;r.RecursionAvailable=true
  if e=w.WriteMsg(r);e!=nil{return}
  if f.within(time.Now()){
   f.replies.Add(1);if b,e:=r.Pack();e==nil{f.replyBytes.Add(uint64(len(b)+64))}
  }
  if path==0&&f.stage.Load()==2{f.postReplies.Add(1)}
 }))
}

type sustainedResult struct {
 total,inWindow uint64
 err error
}
func fillSustained(b []byte,seq uint64,direction byte){
 binary.BigEndian.PutUint64(b,seq)
 for i:=8;i<len(b);i++{b[i]=byte(seq*31+uint64(i)*17)^direction}
}
func sustainedWrite(conn net.Conn,enabled bool,start,end time.Time,direction byte,credit chan struct{},closeAfter <-chan struct{}) sustainedResult{
 time.Sleep(time.Until(start))
 var out sustainedResult
 timer:=time.NewTimer(max(0,time.Until(end)));defer timer.Stop()
 buf:=make([]byte,32*sustainedRecordSize)
 seq:=uint64(0)
 for enabled&&time.Now().Before(end){
  n:=0
  for n<32&&time.Now().Before(end){
   if credit!=nil{
    select{case credit<-struct{}{}:case <-timer.C:goto flush}
    if !time.Now().Before(end){<-credit;break}
   }
   fillSustained(buf[n*sustainedRecordSize:(n+1)*sustainedRecordSize],seq,direction)
   seq++;n++
  }
 flush:
  if n==0{break}
  if e:=rev3Send(conn,buf[:n*sustainedRecordSize]);e!=nil{out.err=e;return out}
  out.total+=uint64(n*sustainedRecordSize)
 }
 // The original proxy closes both sockets on downstream EOF. Keep the
 // destination write side open until the upload sink has drained, so the
 // historical arm is not terminated before its independent verification.
 if closeAfter!=nil{<-closeAfter}
 cw,ok:=conn.(interface{CloseWrite()error});if !ok{out.err=fmt.Errorf("missing half close");return out}
 out.err=cw.CloseWrite();return out
}
func sustainedRead(conn net.Conn,end time.Time,direction byte,credit chan struct{}) sustainedResult{
 var out sustainedResult
 b,want:=make([]byte,sustainedRecordSize),make([]byte,sustainedRecordSize)
 for seq:=uint64(0);;seq++{
  n,e:=io.ReadFull(conn,b)
  if e==io.EOF&&n==0{return out}
  if e!=nil{out.err=e;return out}
  fillSustained(want,seq,direction)
  if !bytes.Equal(b,want){out.err=fmt.Errorf("record %d failed integrity",seq);return out}
  out.total+=sustainedRecordSize
  if time.Now().Before(end){out.inWindow+=sustainedRecordSize}
  if credit!=nil{<-credit}
 }
}
type sustainedPings struct{samples []time.Duration;failures int}
func sustainedPing(conn net.Conn,start,end time.Time)sustainedPings{
 time.Sleep(time.Until(start))
 var out sustainedPings
 for seq:=uint64(0);time.Now().Before(end);seq++{
  b:=make([]byte,16);binary.BigEndian.PutUint64(b,seq)
  at:=time.Now();_ = conn.SetDeadline(at.Add(2*time.Second))
  if rev3Send(conn,b)!=nil||rev3Receive(conn,b)!=nil{out.failures++;return out}
  out.samples=append(out.samples,time.Since(at))
  time.Sleep(100*time.Millisecond)
 }
 return out
}

func rc9SOCKSDial(ctx context.Context,proxy,target string)(net.Conn,error){
 c,e:=(&net.Dialer{}).DialContext(ctx,"tcp",proxy);if e!=nil{return nil,e}
 ok:=false;defer func(){if !ok{c.Close()}}()
 if at,exists:=ctx.Deadline();exists{_ = c.SetDeadline(at)}
 if e=rev3Send(c,[]byte{5,1,0});e!=nil{return nil,e}
 var h [4]byte
 if _,e=io.ReadFull(c,h[:2]);e!=nil||h[0]!=5||h[1]!=0{return nil,fmt.Errorf("SOCKS negotiation: %v",e)}
 request,e:=appendAddress([]byte{5,1,0},target);if e!=nil{return nil,e}
 if e=rev3Send(c,request);e!=nil{return nil,e}
 if _,e=io.ReadFull(c,h[:]);e!=nil||h[0]!=5||h[1]!=0{return nil,fmt.Errorf("SOCKS connect: %v",e)}
 if _,e=readAddress(c,h[3]);e!=nil{return nil,e}
 _=c.SetDeadline(time.Time{});ok=true;return c,nil
}

func TestRC9FullProxyComparison(t *testing.T){
 seconds,e:=strconv.Atoi(os.Getenv("MULTIDNS_SUSTAINED_SECONDS"))
 if e!=nil||seconds==0{t.Skip("opt-in controlled sustained fixture")}
 if seconds!=15&&seconds!=60{t.Fatal("supported duration is 15 or 60 seconds")}
 phase:=os.Getenv("MULTIDNS_SUSTAINED_PHASE")
 upload,download:=phase=="upload"||phase=="duplex",phase=="download"||phase=="duplex"
 if !upload&&!download{t.Fatal("invalid phase")}
 duration:=time.Duration(seconds)*time.Second
 ctx,cancel:=context.WithTimeout(context.Background(),duration+50*time.Second);defer cancel()
 engine:=os.Getenv("MULTIDNS_RC9_ENGINE")
 domain:="rc8.rev3.test"
 if engine=="rev1-auth"||engine=="rev1-reference"{domain=RC9LabDomain}
 const rawKey="local-historical-fixture-only"
 type serverEngine interface{dns.Handler; Cleanup(context.Context)}
 var s serverEngine
 switch engine{
 case "rev1-reference":s,e=reference.NewServer(domain,rawKey)
 case "rev1-auth","rev3":s,e=NewServerWithUsers(domain,rev3TestUsers)
 default:t.Fatal("unknown comparison engine")
 }
 if e!=nil{t.Fatal(e)}
 go s.Cleanup(ctx)
 upstream:=testDNS(t,s)
 var fixture sustainedFixture
 fixture.network=os.Getenv("MULTIDNS_FIXTURE_NETWORK")
 switch fixture.network{case "", "variable", "high-rtt", "narrow", "queue":default:t.Fatal("unknown network fixture")}
 endpoints:=make([]string,50)
 for i:=range endpoints{endpoints[i]=fixture.forward(t,upstream,domain,i,time.Duration(25+10*(i%4))*time.Millisecond)}
 p:=rev3TestProfile(domain,endpoints)
 // These named profiles are for the isolated loopback fixture only.
 // They do not change defaults or authorize traffic on external resolvers.
 setting:=os.Getenv("MULTIDNS_MATRIX_PROFILE")
 switch setting {
 case "", "control":
 case "byte-only": p.UpWireBPS=2000000;p.DownWireBPS=8000000
 case "rate-only": p.MaxQPS=2500;p.PathQPS=250;p.MaxFlight=256
 case "medium": p.MaxQPS=2500;p.PathQPS=250;p.MaxFlight=256;p.UpWireBPS=2000000;p.DownWireBPS=8000000
 case "high": p.MaxQPS=8000;p.PathQPS=800;p.MaxFlight=512;p.UpWireBPS=4000000;p.DownWireBPS=12000000
 case "high-low-queue": p.MaxQPS=8000;p.PathQPS=800;p.MaxFlight=512;p.UpWireBPS=4000000;p.DownWireBPS=12000000;p.LatencyTargetMS=15
 default: t.Fatal("unknown matrix profile")
 }
 if fixture.network=="narrow"{p.MaxQPS=75;p.PathQPS=8;p.MaxFlight=16;p.UpWireBPS=32000;p.DownWireBPS=64000}
 if fixture.network=="high-rtt"{p.TimeoutMS=1600}
 if e=p.Validate();e!=nil{t.Fatal(e)}
 t.Logf("network_fixture=%s",fixture.network)
 for _, ep:=range p.ResolverPool(){host,_,e:=net.SplitHostPort(ep);if e!=nil||!net.ParseIP(host).IsLoopback(){t.Fatal("matrix requires loopback only")}}
 t.Logf("matrix_profile=%s max_qps=%d path_qps=%d max_flight=%d up_wire_Bps=%d down_wire_Bps=%d queue_ms=%d",setting,p.MaxQPS,p.PathQPS,p.MaxFlight,p.UpWireBPS,p.DownWireBPS,p.LatencyTargetMS)
 type clientEngine interface{
  Probe(context.Context)error
  ServeSOCKS(net.Listener)error
  Close()
  StatsJSON()string
 }
 var c clientEngine
 if engine=="rev1-reference"{
  old:=reference.Profile{Domain:domain,Key:rawKey,Adaptive:true,Window:8,TimeoutMS:1000,Groups:[]reference.Group{{Resolvers:endpoints}}}
  c,e=reference.NewClientContext(ctx,old,nil)
  t.Log("Historical source: no matched fixed rate/byte ceilings; reference arm only")
 }else{
  c,e=NewClientContext(ctx,p,nil)
 }
 if e!=nil{t.Fatal(e)};defer c.Close()
 t.Logf("comparison_engine=%s",engine)
 if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
 proxy,e:=net.Listen("tcp","127.0.0.1:0");if e!=nil{t.Fatal(e)};defer proxy.Close()
 go func(){_ = c.ServeSOCKS(proxy)}()
 ping,e:=rc9SOCKSDial(ctx,proxy.Addr().String(),echoTCP(t));if e!=nil{t.Fatal(e)};defer ping.Close()
 type pair struct{client,server net.Conn}
 var pairs []pair
 const streams=4
 for range streams{
  listener,e:=net.Listen("tcp","127.0.0.1:0");if e!=nil{t.Fatal(e)};defer listener.Close()
  type accepted struct{conn net.Conn;err error}
  accept:=make(chan accepted,1);go func(){conn,e:=listener.Accept();accept<-accepted{conn,e}}()
  client,e:=rc9SOCKSDial(ctx,proxy.Addr().String(),listener.Addr().String());if e!=nil{t.Fatal(e)};defer client.Close()
  var server net.Conn
  select{case v:=<-accept:if v.err!=nil{t.Fatal(v.err)};server=v.conn;case <-ctx.Done():t.Fatal(ctx.Err())}
  defer server.Close();pairs=append(pairs,pair{client,server})
 }
 start:=time.Now().Add(100*time.Millisecond);end:=start.Add(duration)
 fixture.start.Store(start.UnixNano());fixture.end.Store(end.UnixNano())
 for _,v:=range pairs{_ = v.server.SetDeadline(end.Add(35*time.Second));_ = v.client.SetDeadline(end.Add(35*time.Second))}
 outage:=seconds==60&&phase=="duplex"
 if outage{
  first:=time.AfterFunc(time.Until(start.Add(20*time.Second)),func(){fixture.stage.Store(1)})
  second:=time.AfterFunc(time.Until(start.Add(25*time.Second)),func(){fixture.stage.Store(2)})
  defer first.Stop();defer second.Stop()
 }
 upW,upR,downW,downR:=make(chan sustainedResult,streams),make(chan sustainedResult,streams),make(chan sustainedResult,streams),make(chan sustainedResult,streams)
 pings:=make(chan sustainedPings,1)
 t.Logf("full_proxy_streams=%d batch_bytes=%d bounded_source_outstanding_bytes_per_stream=%d",streams,32*sustainedRecordSize,64*sustainedRecordSize)
 for _,v:=range pairs{
  upCredit,downCredit:=make(chan struct{},64),make(chan struct{},64)
  uploadDone:=make(chan struct{})
  go func(){upW<-sustainedWrite(v.client,upload,start,end,1,upCredit,nil)}()
  go func(){result:=sustainedRead(v.server,end,1,upCredit);close(uploadDone);upR<-result}()
  go func(){downW<-sustainedWrite(v.server,download,start,end,2,downCredit,uploadDone)}()
  go func(){downR<-sustainedRead(v.client,end,2,downCredit)}()
 }
 go func(){pings<-sustainedPing(ping,start,end)}()
 collect:=func(ch <-chan sustainedResult)sustainedResult{
  var out sustainedResult
  for range streams{
   select{
   case v:=<-ch:out.total+=v.total;out.inWindow+=v.inWindow;if v.err!=nil&&out.err==nil{out.err=v.err}
   case <-ctx.Done():out.err=ctx.Err();return out
   }
  }
  return out
 }
 uw,ur,dw,dr:=collect(upW),collect(upR),collect(downW),collect(downR)
 var ps sustainedPings
 select{case ps=<-pings:case <-ctx.Done():t.Fatal(ctx.Err())}
 sort.Slice(ps.samples,func(i,j int)bool{return ps.samples[i]<ps.samples[j]})
 pct:=func(n int)float64{
  if len(ps.samples)==0{return 0}
  return float64(ps.samples[(len(ps.samples)*n+99)/100-1])/float64(time.Millisecond)
 }
 q:=fixture.queries.Load()
 t.Logf("phase=%s duration=%d upload_sink_bytes=%d download_sink_bytes=%d upload_mbps=%.4f download_mbps=%.4f upload_sent=%d upload_verified_total=%d download_sent=%d download_verified_total=%d pings=%d failures=%d RTT_p50_ms=%.2f RTT_p95_ms=%.2f RTT_p99_ms=%.2f RTT_max_ms=%.2f physical_queries=%d physical_qps=%.2f replies=%d up_wire_bytes=%d down_wire_bytes=%d outage_drops=%d post_outage_replies=%d",
  phase,seconds,ur.inWindow,dr.inWindow,float64(ur.inWindow)*8/float64(seconds)/1e6,float64(dr.inWindow)*8/float64(seconds)/1e6,uw.total,ur.total,dw.total,dr.total,len(ps.samples),ps.failures,pct(50),pct(95),pct(99),pct(100),q,float64(q)/float64(seconds),fixture.replies.Load(),fixture.queryBytes.Load(),fixture.replyBytes.Load(),fixture.drops.Load(),fixture.postReplies.Load())
 t.Logf("client_stats=%s",c.StatsJSON())
 t.Logf("queue_fixture_drops=%d queue_fixture_max_wait_ms=%.2f",fixture.queueDrops.Load(),float64(fixture.queueMaxNS.Load())/float64(time.Millisecond))
 if uw.err!=nil||ur.err!=nil||dw.err!=nil||dr.err!=nil{t.Fatalf("transfer failure up-write=%v up-read=%v down-write=%v down-read=%v",uw.err,ur.err,dw.err,dr.err)}
 if uw.total!=ur.total||dw.total!=dr.total{t.Fatal("receiver byte conservation failed")}
 if upload&&ur.inWindow==0||download&&dr.inWindow==0{t.Fatal("no in-window delivery")}
 if ps.failures!=0||len(ps.samples)<max(1,seconds/2){t.Fatal("interactive continuity gate failed")}
 if engine!="rev1-reference"{
  if q>uint64(seconds*p.MaxQPS+2){t.Fatal("global physical transaction ceiling exceeded")}
  for i:=range fixture.paths{if n:=fixture.paths[i].Load();n>uint64(seconds*p.PathQPS+2){t.Fatalf("path %d exceeded configured ceiling: %d",i,n)}}
 }
 if outage&&(fixture.drops.Load()==0||fixture.postReplies.Load()==0){t.Fatal("outage/recovery not exercised")}
 // Functional/continuity qualification only. Report target misses rather
 // than treating an impossible configured throughput objective as passed.
 if pct(50)>100||pct(95)>150{t.Log("provisional loaded RTT objective missed")}
 if upload&&float64(ur.inWindow)*8/float64(seconds)/1e6<1.5{t.Log("upload performance objective missed")}
 if download&&float64(dr.inWindow)*8/float64(seconds)/1e6<1.5{t.Log("download performance objective missed")}
}
