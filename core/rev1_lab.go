package core

import (
 "context"
 "crypto/sha256"
 "encoding/binary"
 "encoding/json"
 "fmt"
 "net"
 "time"

 rev1lab "github.com/Septonious/multidns/internal/rev1lab"
 "github.com/Septonious/multidns/transport/v2/scheduler"
 "github.com/Septonious/multidns/transport/v2/wire"
 "github.com/miekg/dns"
)

// RC9 is an explicit isolated side experiment. Ordinary profiles retain
// the RC8 runtime. The reserved domain also domain-separates handshake keys.
const RC9LabDomain=rev1lab.LabDomain
const rc9ReadMax=700
const rc9UpCost=360
const rc9DownCost=1296

func rc9Loopback(ep string)bool{
 h,_,e:=net.SplitHostPort(ep);return e==nil&&net.ParseIP(h)!=nil&&net.ParseIP(h).IsLoopback()
}
func rc9Interval(rate int)time.Duration{return (time.Second+time.Duration(rate)-1)/time.Duration(rate)}
func rc9WireInterval(bytes,rate int)time.Duration{return (time.Duration(bytes)*time.Second+time.Duration(rate)-1)/time.Duration(rate)}
func(c *Client)initRev1Lab(protector Protector)error{
 p:=c.Profile
 if p.ProtocolVersion!=3{return fmt.Errorf("RC9 lab requires Rev3 authentication")}
 eps:=p.ResolverPool()
 paths:=map[string]scheduler.Limits{}
 old:=rev1lab.Profile{Domain:p.Domain,Key:"local-memory-codec-only",Adaptive:true,Window:8,TimeoutMS:p.TimeoutMS,DefaultAction:"tunnel",LatencyTargetMS:p.LatencyTargetMS,ResolverSettings:map[string]rev1lab.ResolverSettings{}}
 down:=rc9ReadMax
 up:=v3UploadCapacity(p.Domain)-rev1lab.LabRequestHeader
 for _,ep:=range eps{
  if !rc9Loopback(ep){return fmt.Errorf("RC9 lab requires literal loopback resolvers")}
  st:=p.ResolverSettings[ep];mtu:=st.MTU;if mtu==0{mtu=1232}
  txt:=st.TXTBytes;if txt==0{txt=v2MaxTXT}
  q,e:=v2Query(v3DataLabel,make([]byte,wire.V3Overhead+rev1lab.LabRequestHeader),p.Domain,mtu);if e!=nil{return e}
  down=min(down,v2ReplyCapacity(q,mtu,txt,1000)-wire.V3Overhead-1)
  flight:=min(32,p.MaxFlight);if st.Transport=="tcp"{flight=1}
  paths[ep]=scheduler.Limits{Interval:rc9Interval(p.PathQPS),InFlight:flight,UpBytes:rc9UpCost*flight,DownBytes:rc9DownCost*flight}
  old.ResolverSettings[ep]=rev1lab.ResolverSettings{MTU:mtu}
 }
 for _,g:=range p.Groups{old.Groups=append(old.Groups,rev1lab.Group{Name:g.Name,Resolvers:append([]string(nil),g.Resolvers...)})}
 if up<32||down<32{return fmt.Errorf("RC9 lab packet capacity too small")}
 interval:=max(rc9Interval(p.MaxQPS),rc9WireInterval(rc9UpCost,p.UpWireBPS),rc9WireInterval(rc9DownCost,p.DownWireBPS))
 gate,e:=scheduler.New(scheduler.Limits{Interval:interval,InFlight:p.MaxFlight,UpBytes:rc9UpCost*p.MaxFlight,DownBytes:rc9DownCost*p.MaxFlight},paths)
 if e!=nil{return e};c.labGate=gate
 lab,e:=rev1lab.NewLabClient(c.ctx,old,protector,c.rev1LabExchange,up,down)
 if e!=nil{return e};c.lab=lab;c.uploadSize=up;return nil
}
func(c *Client)rev1LabKeys(ctx context.Context)(*clientSession,error){
 c.labMu.Lock();defer c.labMu.Unlock()
 if c.labSession!=nil{return c.labSession,nil}
 keys,e:=c.handshake(ctx);if e!=nil{return nil,e}
 send,e:=wire.NewSender(keys.Send);if e!=nil{return nil,e}
 receive,e:=wire.NewReceiver(keys.Receive);if e!=nil{return nil,e}
 c.labSession=&clientSession{send:send,receive:receive,created:time.Now()}
 return c.labSession,nil
}
func(c *Client)rev1LabPhysical(ctx context.Context,q *dns.Msg,ep,network string)(*dns.Msg,error){
 for{
  if e:=ctx.Err();e!=nil{return nil,e}
  id,next,e:=c.labGate.TryAcquire(time.Now(),ep,scheduler.Cost{Up:rc9UpCost,Down:rc9DownCost})
  if e==nil{
   defer c.labGate.Complete(id)
   // Keep the physical lease until the bounded exchange actually returns.
   attempt,cancel:=context.WithTimeout(c.ctx,time.Duration(c.Profile.TimeoutMS)*time.Millisecond);defer cancel()
   c.queries.Add(1)
   return c.physicalDNS(attempt,q,ep,network)
  }
  if e!=scheduler.ErrBusy{return nil,e}
  delay:=time.Millisecond
  if !next.IsZero(){delay=max(50*time.Microsecond,min(delay,time.Until(next)))}
  timer:=time.NewTimer(delay)
  select{case <-timer.C:case <-ctx.Done():timer.Stop();return nil,ctx.Err();case <-c.ctx.Done():timer.Stop();return nil,net.ErrClosed}
 }
}
func(c *Client)rev1LabExchange(ctx context.Context,ep,_ string,plain []byte)([]byte,error){
 if !rc9Loopback(ep){return nil,fmt.Errorf("nonlocal RC9 endpoint")}
 s,e:=c.rev1LabKeys(ctx);if e!=nil{return nil,e}
 packet,e:=s.send.Seal(plain);if e!=nil{return nil,e}
 settings:=c.Profile.ResolverSettings[ep];mtu:=settings.MTU;if mtu==0{mtu=1232}
 q,e:=v2Query(v3DataLabel,packet,c.Profile.Domain,mtu);if e!=nil{return nil,e}
 c.logicalSent.Add(1)
 network:="udp";if settings.Transport=="tcp"{network="tcp"}
 reply,e:=c.rev1LabPhysical(ctx,q,ep,network)
 if e==nil&&network=="udp"&&settings.Transport!="udp"&&matchedTruncation(q,reply){
  reply,e=c.rev1LabPhysical(ctx,q,ep,"tcp")
 }
 if e!=nil{return nil,e}
 raw,e:=v2ParseReply(q,reply);if e!=nil{return nil,e}
 data,e:=s.receive.OpenBound(raw,packetBinding(packet,true));if e!=nil{return nil,e}
 c.replies.Add(1);c.logicalDelivered.Add(1)
 return data,nil
}
type rc9PendingReply struct{digest [32]byte; done chan struct{}; packet []byte; err error}
func(v *v2ServerSession)exchangeRev1Lab(req *dns.Msg,packet []byte,now time.Time)([]byte,error){
 if v.closed.Load()||now.Sub(v.created)>v2SessionLifetime||now.Sub(time.Unix(0,v.last.Load()))>v2SessionIdle{return nil,errV2DNS}
 seq:=binary.BigEndian.Uint32(packetBinding(packet,true));digest:=sha256.Sum256(packet)
 v.mu.Lock()
 cached:=&v.cache[seq%v2ReplayCache]
 if cached.valid&&cached.seq==seq{
  if cached.request!=digest{v.mu.Unlock();return nil,errV2DNS}
  b:=cached.packet;v.mu.Unlock();return b,nil
 }
 if p:=v.labPending[seq];p!=nil{
  if p.digest!=digest{v.mu.Unlock();return nil,errV2DNS}
  v.mu.Unlock();<-p.done;return p.packet,p.err
 }
 plain,e:=v.receive.Open(packet);if e!=nil{v.mu.Unlock();return nil,e}
 if v.labPending==nil{v.labPending=map[uint32]*rc9PendingReply{}}
 pending:=&rc9PendingReply{digest:digest,done:make(chan struct{})};v.labPending[seq]=pending
 v.last.Store(now.UnixNano());v.mu.Unlock()
 room:=v2ReplyCapacity(req,v2DNSLimit(req),v2MaxTXT,v.receiveLimit)-wire.V3Overhead
 var reply []byte
 if room<1{e=errV2DNS}else{
  var data []byte
  data,e=v.lab.Handle(uint64(v.identity.Session),plain,room)
  if e==nil{reply,e=v.send.SealBound(data,packetBinding(packet,true))}
 }
 v.mu.Lock()
 if e==nil{
  cached=&v.cache[seq%v2ReplayCache]
  if !cached.valid||cached.seq<seq{*cached=v2CachedReply{valid:true,seq:seq,request:digest,packet:reply}}
 }
 pending.packet,pending.err=reply,e
 delete(v.labPending,seq);close(pending.done);v.mu.Unlock()
 return reply,e
}
func(c *Client)rev1LabStats()Stats{
 s:=c.lab.Stats()
 return Stats{TransportVersion:TransportVersion,SessionSeconds:time.Since(c.started).Seconds(),Queries:c.queries.Load(),Replies:c.replies.Load(),LogicalPackets:c.logicalSent.Load(),LogicalDelivered:c.logicalDelivered.Load(),PacketRetries:s.Retries,NetworkChanges:c.networkChanges.Load(),Uploaded:s.Uploaded,Downloaded:s.Downloaded,Streams:int(s.Streams),UploadPayloadBytes:s.UploadPayloadBytes,RaceWidth:1}
}
func(c *Client)rev1LabJSON(raw string)string{
 var fields map[string]any
 if json.Unmarshal([]byte(raw),&fields)!=nil{fields=map[string]any{}}
 fields["transport_version"]=TransportVersion
 fields["transport_engine"]="rev1-authenticated-loopback"
 fields["physical_queries"]=c.queries.Load()
 fields["physical_replies"]=c.replies.Load()
 b,_:=json.Marshal(fields);return string(b)
}
