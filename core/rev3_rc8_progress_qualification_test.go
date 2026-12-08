package core

import (
 "bytes"
 "context"
 "encoding/json"
 "fmt"
 "io"
 "net"
 "os"
 "sort"
 "sync/atomic"
 "testing"
 "time"

 "github.com/miekg/dns"
)

// Four independent upload producers fill their own reliable send windows;
// a fifth stream measures interactive echo. Each destination is loopback.
func TestRC8MultiStreamUploadProgress(t *testing.T){
 if os.Getenv("MULTIDNS_RC8_PROGRESS")!="1"{t.Skip("opt-in local workload")}
 mode:=os.Getenv("MULTIDNS_RC8_NETWORK")
 if mode!="stable"&&mode!="variable"&&mode!="local-high"{t.Fatal("unknown fixture")}
 ctx,cancel:=context.WithTimeout(context.Background(),110*time.Second);defer cancel()
 s,e:=NewServerWithUsers("t.fixture.test",rev3TestUsers);if e!=nil{t.Fatal(e)}
 go s.Cleanup(ctx)
 upstream:=testDNS(t,s)
 var serial,queries,drops atomic.Uint64
 var endpoints []string
 for i:=range 15{
  delay:=time.Duration(25+10*(i%4))*time.Millisecond
  endpoints=append(endpoints,testDNS(t,dns.HandlerFunc(func(w dns.ResponseWriter,q *dns.Msg){
   if len(q.Question)!=1||q.Question[0].Qtype!=dns.TypeTXT{return}
   n:=serial.Add(1);queries.Add(1)
   if v2Kind(q)==v3DataLabel&&n%101==0{drops.Add(1);return}
   d:=delay
   if mode=="variable"{d+=time.Duration((n*17)%65)*time.Millisecond}
   time.Sleep(d)
   r,_,err:=(&dns.Client{Net:"udp",UDPSize:1232,Timeout:time.Second}).Exchange(q.Copy(),upstream)
   if err==nil&&r!=nil{r.Authoritative=false;r.RecursionAvailable=true;_ = w.WriteMsg(r)}
  })))
 }
 p:=rev3TestProfile(s.Domain,endpoints)
 for _,ep:=range p.ResolverPool(){host,_,e:=net.SplitHostPort(ep);if e!=nil||!net.ParseIP(host).IsLoopback(){t.Fatal("nonlocal fixture")}}
 if mode=="local-high"{p.MaxQPS=8000;p.PathQPS=800;p.MaxFlight=512;p.UpWireBPS=4000000;p.DownWireBPS=12000000}
 c,e:=NewClientContext(ctx,p,nil);if e!=nil{t.Fatal(e)};defer c.Close()
 if e=c.Probe(ctx);e!=nil{t.Fatal(e)}
 ping,e:=c.DialContext(ctx,"tcp",echoTCP(t));if e!=nil{t.Fatal(e)};defer ping.Close()
 const streams=4
 size:=65536
 if mode=="variable"{size=16384}
 if mode=="local-high"{size=1<<20}
 type pair struct{ source,sink net.Conn; data []byte }
 var pairs []pair
 for i:=range streams{
  l,e:=net.Listen("tcp","127.0.0.1:0");if e!=nil{t.Fatal(e)}
  defer l.Close()
  accepted:=make(chan net.Conn,1)
  go func(){x,e:=l.Accept();if e==nil{accepted<-x}}()
  a,e:=c.DialContext(ctx,"tcp",l.Addr().String());if e!=nil{t.Fatal(e)};defer a.Close()
  var b net.Conn
  select{case b=<-accepted:case <-ctx.Done():t.Fatal(ctx.Err())};defer b.Close()
  deadline,_:=ctx.Deadline();_ = a.SetDeadline(deadline);_ = b.SetDeadline(deadline)
  data:=make([]byte,size)
  for j:=range data{data[j]=byte(j*31+i*17+j/256)}
  pairs=append(pairs,pair{a,b,data})
 }
 q0:=queries.Load()
 start:=time.Now()
 var received atomic.Uint64
 done:=make(chan error,2*streams)
 for _,v:=range pairs{
  go func(){
   err:=rev3Send(v.source,v.data)
   if err==nil{err=v.source.(interface{CloseWrite()error}).CloseWrite()}
   done<-err
  }()
  go func(){
   buf:=make([]byte,1024)
   for off:=0;off<len(v.data);{
    n,e:=io.ReadFull(v.sink,buf)
    if e!=nil{done<-e;return}
    if !bytes.Equal(buf[:n],v.data[off:off+n]){done<-fmt.Errorf("payload mismatch at %d",off);return}
    off+=n;received.Add(uint64(n))
   }
   n,e:=v.sink.Read(buf[:1]);if n!=0||e!=io.EOF{done<-fmt.Errorf("unexpected tail %d %v",n,e);return}
   done<-nil
  }()
 }
 stop:=make(chan struct{})
 pingDone:=make(chan struct{})
 var pings,failures atomic.Uint64
 var maxPing atomic.Int64
 var echoSamples []time.Duration
 go func(){
  defer close(pingDone)
  for{
   select{case <-stop:return;default:}
   at:=time.Now();_ = ping.SetDeadline(at.Add(3*time.Second))
   e:=rev3Send(ping,[]byte("echo"));if e==nil{e=rev3Receive(ping,[]byte("echo"))}
   if e!=nil{failures.Add(1);return}
   pings.Add(1);elapsed:=time.Since(at);echoSamples=append(echoSamples,elapsed);d:=elapsed.Nanoseconds();if d>maxPing.Load(){maxPing.Store(d)}
   select{case <-stop:return;case <-time.After(100*time.Millisecond):}
  }
 }()
 stopped:=false
 defer func(){if !stopped{close(stop);_ = ping.Close();<-pingDone}}()
 ticker:=time.NewTicker(100*time.Millisecond);defer ticker.Stop()
 var queues []uint64
 lastAt:=start;lastBytes:=uint64(0);maxGap:=time.Duration(0)
 for n:=0;n<2*streams;{
  select{
  case e:=<-done:if e!=nil{t.Fatal(e)};n++
  case now:=<-ticker.C:
   queues=append(queues,c.Stats().Queue.PendingBytes)
   b:=received.Load();if b!=lastBytes{maxGap=max(maxGap,now.Sub(lastAt));lastAt=now;lastBytes=b}
  case <-ctx.Done():t.Fatal(ctx.Err())
  }
 }
 elapsed:=time.Since(start)
 maxGap=max(maxGap,time.Since(lastAt))
 close(stop);<-pingDone;stopped=true
 sort.Slice(queues,func(i,j int)bool{return queues[i]<queues[j]})
 sort.Slice(echoSamples,func(i,j int)bool{return echoSamples[i]<echoSamples[j]})
 var queueMax,queueP95 uint64;var echoP95 time.Duration
 if len(queues)>0{queueMax=queues[len(queues)-1];queueP95=queues[(len(queues)*95+99)/100-1]}
 if len(echoSamples)>0{echoP95=echoSamples[(len(echoSamples)*95+99)/100-1]}
 if received.Load()!=uint64(size*streams){t.Fatal("sink count",received.Load())}
 if failures.Load()!=0||pings.Load()==0{t.Fatal("interactive failure",failures.Load(),pings.Load())}
 var stats map[string]any
 if e=json.Unmarshal([]byte(c.StatsJSON()),&stats);e!=nil{t.Fatal(e)}
 t.Logf("rc8_progress mode=%s streams=%d sink_bytes=%d duration_ms=%.2f upload_mbps=%.4f physical_queries=%d drops=%d max_progress_gap_ms=%.2f max_echo_ms=%.2f echo_p95_ms=%.2f queue_p95_bytes=%d queue_max_bytes=%d pings=%d failures=%d",
  mode,streams,received.Load(),float64(elapsed)/1e6,float64(received.Load())*8/elapsed.Seconds()/1e6,queries.Load()-q0,drops.Load(),float64(maxGap)/1e6,float64(maxPing.Load())/1e6,float64(echoP95)/1e6,queueP95,queueMax,pings.Load(),failures.Load())
 t.Logf("final_stats=%s",c.StatsJSON())
}
