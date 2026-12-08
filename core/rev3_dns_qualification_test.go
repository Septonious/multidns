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
 "strings"
 "sync/atomic"
 "testing"
 "time"

 "github.com/miekg/dns"
)

// This test is intentionally opt-in. It is also copied verbatim to the pinned
// Rev1 checkout. No external DNS server, arbitrary destination, or scan is used.
type rev3ForwardCounters struct {
 queries, replies, queryBytes, replyBytes, failures atomic.Uint64
}

func rev3Forwarder(t *testing.T, upstream, domain string, delay time.Duration, c *rev3ForwardCounters) string {
 t.Helper()
 return testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
  c.queries.Add(1)
  if b, err := q.Pack(); err == nil { c.queryBytes.Add(uint64(len(b))) }
  refuse := func(code int) {
   c.failures.Add(1)
   r := new(dns.Msg)
   r.SetRcode(q, code)
   _ = w.WriteMsg(r)
  }
  if q.Response || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 ||
   q.Question[0].Qclass != dns.ClassINET || q.Question[0].Qtype != dns.TypeTXT ||
   !strings.HasSuffix(strings.ToLower(q.Question[0].Name), "."+domain+".") {
   refuse(dns.RcodeRefused)
   return
  }
  time.Sleep(delay)
  client := &dns.Client{Net:"udp", UDPSize:1232, Timeout:time.Second}
  r, _, err := client.Exchange(q.Copy(), upstream)
  if err != nil || r == nil {
   refuse(dns.RcodeServerFailure)
   return
  }
  r.Authoritative = false
  r.RecursionAvailable = true
  if b, err := r.Pack(); err == nil { c.replyBytes.Add(uint64(len(b))) }
  if err := w.WriteMsg(r); err != nil { c.failures.Add(1); return }
  c.replies.Add(1)
 }))
}

type rev3Outcome struct {
 at time.Time
 err error
}

func rev3Send(w io.Writer, b []byte) error {
 n, err := io.Copy(w, bytes.NewReader(b))
 if err == nil && n != int64(len(b)) { return io.ErrShortWrite }
 return err
}

func rev3Receive(r io.Reader, want []byte) error {
 got := make([]byte, len(want))
 if _, err := io.ReadFull(r, got); err != nil { return err }
 if !bytes.Equal(got, want) { return fmt.Errorf("payload mismatch") }
 return nil
}

// Server-side verified upload and client-side verified download are measured
// independently. A completed local write is never counted as sink delivery.
func rev3Transfer(t *testing.T, ctx context.Context, c *Client, ping net.Conn, upload, download []byte) {
 t.Helper()
 listener, err := net.Listen("tcp", "127.0.0.1:0")
 if err != nil { t.Fatal(err) }
 defer listener.Close()
 serverReady := make(chan error, 1)
 startServer := make(chan struct{})
 serverRead := make(chan rev3Outcome, 1)
 serverWrite := make(chan error, 1)
 go func() {
  s, err := listener.Accept()
  serverReady <- err
  if err != nil { return }
  defer s.Close()
  deadline, _ := ctx.Deadline()
  _ = s.SetDeadline(deadline)
  select { case <-startServer: case <-ctx.Done(): return }
  go func(){ serverWrite <- rev3Send(s, download) }()
  e := rev3Receive(s, upload)
  serverRead <- rev3Outcome{time.Now(), e}
  // Keep the connection alive until its writer is done and the client closes
  // or the phase deadline expires. Closing immediately can discard queued data.
  <-serverWrite
  _ = s.SetReadDeadline(deadline)
  _, _ = io.Copy(io.Discard, s)
 }()
 conn, err := c.DialContext(ctx, "tcp", listener.Addr().String())
 if err != nil { t.Fatal(err) }
 defer conn.Close()
 select {
 case err := <-serverReady: if err != nil { t.Fatal(err) }
 case <-ctx.Done(): t.Fatal(ctx.Err())
 }
 deadline, _ := ctx.Deadline()
 _ = conn.SetDeadline(deadline)
 stop := make(chan struct{})
 pingDone := make(chan []time.Duration, 1)
 pingErrors := make(chan int, 1)
 start := time.Now()
 close(startServer)
 go func() {
  var samples []time.Duration
  failures := 0
  for i := 0; ; i++ {
   select { case <-stop: pingDone <- samples; pingErrors <- failures; return; default: }
   p := []byte(fmt.Sprintf("ping-%08d", i))
   at := time.Now()
   _ = ping.SetDeadline(at.Add(2*time.Second))
   if err := rev3Send(ping,p); err != nil { failures++; break }
   if err := rev3Receive(ping,p); err != nil { failures++; break }
   samples = append(samples,time.Since(at))
   select { case <-stop: pingDone <- samples; pingErrors <- failures; return; case <-time.After(100*time.Millisecond): }
  }
  pingDone <- samples
  pingErrors <- failures
 }()
 clientWrite := make(chan error, 1)
 go func(){ clientWrite <- rev3Send(conn, upload) }()
 e := rev3Receive(conn, download)
 down := rev3Outcome{time.Now(), e}
 var up rev3Outcome
 select { case up = <-serverRead: case <-ctx.Done(): up.err=ctx.Err() }
 close(stop)
 samples := <-pingDone
 failures := <-pingErrors
 if err := <-clientWrite; err != nil { t.Fatal(err) }
 if up.err != nil || down.err != nil { t.Fatalf("sink delivery failed: upload=%v download=%v",up.err,down.err) }
 sort.Slice(samples,func(i,j int)bool{return samples[i]<samples[j]})
 percentile := func(p int) float64 {
  if len(samples)==0 { return 0 }
  return float64(samples[(len(samples)*p+99)/100-1])/float64(time.Millisecond)
 }
 rate := func(n int, at time.Time) float64 {
  if n==0 { return 0 }
  return float64(n*8)/at.Sub(start).Seconds()/1e6
 }
 t.Logf("verified_upload_bytes=%d verified_download_bytes=%d upload_mbps=%.4f download_mbps=%.4f ping_samples=%d ping_failures=%d ping_p50_ms=%.2f ping_p95_ms=%.2f ping_p99_ms=%.2f",
  len(upload),len(download),rate(len(upload),up.at),rate(len(download),down.at),len(samples),failures,percentile(50),percentile(95),percentile(99))
 if len(samples)==0 || failures!=0 { t.Fatal("interactive echo failed during transfer") }
}

func TestRev3DNSForwarderQualification(t *testing.T) {
 if os.Getenv("MULTIDNS_REV3_QUALIFY")!="1" { t.Skip("opt-in controlled DNS comparison") }
 baseline := os.Getenv("MULTIDNS_REV3_BASELINE")
 modes := []string{"single","race"}
 if baseline=="rev1" { modes=[]string{"adaptive-rev1"} }
 for _, mode := range modes {
  t.Run(mode,func(t *testing.T){
   ctx,cancel:=context.WithTimeout(context.Background(),90*time.Second)
   defer cancel()
   const domain="t.fixture.test"
   const key="local-fixture-key-0123456789"
   s,err:=NewServer(domain,key)
   if err!=nil { t.Fatal(err) }
   go s.Cleanup(ctx)
   upstream:=testDNS(t,s)
   var counts rev3ForwardCounters
   var endpoints []string
   for _, ms:=range []int{25,35,45,55}{
    endpoints=append(endpoints,rev3Forwarder(t,upstream,domain,time.Duration(ms)*time.Millisecond,&counts))
   }
   // Rev1 ignores the v2-specific caps. The fixture therefore reports actual
   // physical queries and bytes; this is not yet a matched-budget comparison.
   b,err:=json.Marshal(map[string]any{
    "domain":domain,"key":key,"groups":[]Group{{Name:"fixture",Resolvers:endpoints}},
    "adaptive":true,"timeout_ms":1000,"window":32,"race_resolvers":mode=="race",
    "max_qps":500,"path_qps":40,"max_flight":128,"up_wire_bps":200000,"down_wire_bps":800000,
   })
   if err!=nil { t.Fatal(err) }
   p,err:=ParseProfile(string(b));if err!=nil { t.Fatal(err) }
   c,err:=NewClientContext(ctx,p,nil);if err!=nil { t.Fatal(err) }
   defer c.Close()
   if err=c.Probe(ctx);err!=nil { t.Fatal(err) }
   for _,phase:=range []struct{name string; up,down int}{
    {"upload",8192,0},{"download",0,32768},{"duplex",8192,32768},
   }{
    t.Run(phase.name,func(t *testing.T){
     phaseCtx,phaseCancel:=context.WithTimeout(ctx,25*time.Second)
     defer phaseCancel()
     ping,err:=c.DialContext(phaseCtx,"tcp",echoTCP(t))
     if err!=nil { t.Fatal(err) }
     defer ping.Close()
     // Explicit initial echo to prove idle application RTT and stream readiness.
     before:=time.Now()
     if err=ping.SetDeadline(before.Add(3*time.Second));err!=nil { t.Fatal(err) }
     if err=rev3Send(ping,[]byte("idle"));err!=nil { t.Fatal(err) }
     if err=rev3Receive(ping,[]byte("idle"));err!=nil { t.Fatal(err) }
     t.Logf("idle_echo_ms=%.2f",float64(time.Since(before))/float64(time.Millisecond))
     q0,r0,u0,d0,f0:=counts.queries.Load(),counts.replies.Load(),counts.queryBytes.Load(),counts.replyBytes.Load(),counts.failures.Load()
     rev3Transfer(t,phaseCtx,c,ping,bytes.Repeat([]byte{0x69},phase.up),bytes.Repeat([]byte{0x93},phase.down))
     t.Logf("forwarder_queries=%d replies=%d packed_query_bytes=%d packed_reply_bytes=%d forwarder_errors=%d",counts.queries.Load()-q0,counts.replies.Load()-r0,counts.queryBytes.Load()-u0,counts.replyBytes.Load()-d0,counts.failures.Load()-f0)
    })
   }
   t.Logf("client_stats=%s",c.StatsJSON())
   if counts.queries.Load()==0||counts.replies.Load()==0 { t.Fatal("no DNS forwarder traffic observed") }
  })
 }
}
