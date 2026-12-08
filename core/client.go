package core

import (
 "bytes"
 "context"
 "encoding/base64"
 "encoding/binary"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net"
 "strconv"
 "sync"
 "sync/atomic"
 "time"

 rev1lab "github.com/Septonious/multidns/internal/rev1lab"
 "github.com/Septonious/multidns/transport/v2/scheduler"
 "github.com/Septonious/multidns/transport/v2/session"
 "github.com/Septonious/multidns/transport/v2/wire"
 "github.com/miekg/dns"
)

const TransportVersion="3.0.0-rc9"
const legacyTransportVersion="2.0.0-rc9"
const maxPacketRetries=1

type Protector interface{Protect(fd int)bool}
type Stats struct {
 TransportVersion string `json:"transport_version"`
 SessionSeconds float64 `json:"session_seconds"`
 Queries uint64 `json:"queries"`
 Replies uint64 `json:"replies"`
 LogicalPackets uint64 `json:"logical_packets"`
 LogicalDelivered uint64 `json:"logical_delivered"`
 DuplicateReplies uint64 `json:"duplicate_replies"`
 PacketRetries uint64 `json:"packet_retries"`
 ObsoleteRetries uint64 `json:"obsolete_exact_retries"`
 StaleRemoteHints uint64 `json:"stale_remote_hints"`
 EmptyLogicalPackets uint64 `json:"empty_logical_packets"`
 LogicalFrameBytes uint64 `json:"logical_frame_bytes"`
 LastUploadProgressAgeMS int64 `json:"last_upload_progress_age_ms"`
 FailedPackets uint64 `json:"failed_packets"`
 NetworkChanges uint64 `json:"network_changes"`
 Uploaded uint64 `json:"uploaded"`
 Downloaded uint64 `json:"downloaded"`
 Streams int `json:"streams"`
 UploadPayloadBytes int `json:"upload_payload_bytes"`
 RaceWidth int `json:"race_width"`
 AckedBytes uint64 `json:"peer_accepted_bytes"`
 ConsumedBytes uint64 `json:"peer_consumed_bytes"`
 AbandonedAttempts uint64 `json:"abandoned_attempts"`
 Queue session.QueueSnapshot `json:"stream_queue"`
 Accounting session.AccountingSnapshot `json:"lifetime_accounting"`
}

type Client struct {
 Profile Profile
 ctx context.Context
 cancel context.CancelFunc
 dialer *net.Dialer
 controller *scheduler.Controller
 lab *rev1lab.Client
 labGate *scheduler.Gate
 labMu sync.Mutex
 labSession *clientSession
 started time.Time
 uploadSize int
 mu sync.Mutex
 active *clientSession
 connecting chan struct{}
 socketsMu sync.Mutex
 sockets map[string]*dnsSocket
 socketEpoch uint64
 namesMu sync.RWMutex
 names map[string]nameEntry
 proxies sync.Map
 diagnostics atomic.Bool
 account session.Accounting
 queries,replies,logicalSent,logicalDelivered,duplicates,packetRetries,failedPackets,networkChanges,uploaded,downloaded,acked,consumed,abandoned atomic.Uint64
 obsoleteRetries,staleRemoteHints,emptyLogicalPackets,logicalFrameBytes atomic.Uint64
 lastUploadProgress atomic.Int64
}

type clientSession struct {
 mux *session.Mux
 send *wire.Sender
 receive *wire.Receiver
 ready chan struct{}
 created time.Time
}
type packetWork struct {
 query *dns.Msg
 packet,payload,winner []byte
 pair [2]string
 remaining,retries int
 foreground,useful,probe bool
 created time.Time
 mtu,txtLimit int
}
type attemptResult struct {
 work *packetWork
 admission scheduler.Admission
 packet []byte
 observation scheduler.Observation
 err error
}

func NewClient(p Profile,protector Protector)(*Client,error){
 return NewClientContext(context.Background(),p,protector)
}
func NewClientContext(parent context.Context,p Profile,protector Protector)(*Client,error){
 if e:=p.Validate();e!=nil{return nil,e}
 cfg:=scheduler.Config{MaxQPS:p.MaxQPS,PathQPS:p.PathQPS,MaxFlight:p.MaxFlight,UpWireBPS:p.UpWireBPS,DownWireBPS:p.DownWireBPS,QueueTarget:time.Duration(p.LatencyTargetMS)*time.Millisecond,ExchangeTimeout:time.Duration(p.TimeoutMS)*time.Millisecond,MeasuredStartup:p.ProtocolVersion==3}
 for _,ep:=range p.ResolverPool(){
  settings:=p.ResolverSettings[ep];mtu:=settings.MTU;if mtu==0{mtu=1232}
  cfg.Paths=append(cfg.Paths,scheduler.PathConfig{Endpoint:ep,MTU:mtu,Transport:settings.Transport,MaxFlight:min(32,p.MaxFlight)})
 }
 controller,e:=scheduler.NewController(cfg);if e!=nil{return nil,e}
 ctx,cancel:=context.WithCancel(parent)
 c:=&Client{Profile:p,ctx:ctx,cancel:cancel,controller:controller,started:time.Now(),uploadSize:v2UploadCapacity(p.Domain),
  sockets:map[string]*dnsSocket{},names:map[string]nameEntry{},dialer:&net.Dialer{Timeout:10*time.Second}}
 if p.ProtocolVersion==3{c.uploadSize=v3UploadCapacity(p.Domain)}
 c.dialer.Control = protectSocket(protector)
 c.diagnostics.Store(true)
 if p.Domain==RC9LabDomain{if e=c.initRev1Lab(protector);e!=nil{c.Close();return nil,e}}
 return c,nil
}
func(c *Client)Close(){
 c.cancel()
 if c.lab!=nil{c.lab.Close()}
 c.mu.Lock();s:=c.active;c.mu.Unlock()
 if s!=nil{s.mux.Close()}
 c.socketsMu.Lock()
 for _,s:=range c.sockets{s.close()};clear(c.sockets);c.socketEpoch++
 c.socketsMu.Unlock()
 c.proxies.Range(func(k,v any)bool{_ = k.(net.Conn).Close();return true})
}
func(c *Client)Stats()Stats{
 if c.lab!=nil{return c.rev1LabStats()}
 c.mu.Lock();s:=c.active;c.mu.Unlock()
 n:=0;var q session.QueueSnapshot;if s!=nil{n=s.mux.Streams();q=s.mux.QueueSnapshot(time.Now())}
 version:=legacyTransportVersion;if c.Profile.ProtocolVersion==3{version=TransportVersion}
 age:=int64(-1);if at:=c.lastUploadProgress.Load();at!=0{age=max(0,time.Since(time.Unix(0,at)).Milliseconds())}
 return Stats{TransportVersion:version,SessionSeconds:time.Since(c.started).Seconds(),Queries:c.queries.Load(),Replies:c.replies.Load(),LogicalPackets:c.logicalSent.Load(),LogicalDelivered:c.logicalDelivered.Load(),DuplicateReplies:c.duplicates.Load(),PacketRetries:c.packetRetries.Load(),ObsoleteRetries:c.obsoleteRetries.Load(),StaleRemoteHints:c.staleRemoteHints.Load(),EmptyLogicalPackets:c.emptyLogicalPackets.Load(),LogicalFrameBytes:c.logicalFrameBytes.Load(),LastUploadProgressAgeMS:age,FailedPackets:c.failedPackets.Load(),NetworkChanges:c.networkChanges.Load(),Uploaded:c.uploaded.Load(),Downloaded:c.downloaded.Load(),Streams:n,UploadPayloadBytes:c.uploadSize,RaceWidth:c.raceWidth(),AckedBytes:c.acked.Load(),ConsumedBytes:c.consumed.Load(),AbandonedAttempts:c.abandoned.Load(),Queue:q,Accounting:c.account.Snapshot()}
}
func(c *Client)StatsJSON()string{
 if c.lab!=nil{return c.rev1LabJSON(c.lab.StatsJSON())}
 b,_:=json.Marshal(struct{Stats;scheduler.ControllerSnapshot;Groups []Group `json:"groups"`}{c.Stats(),c.controller.Snapshot(time.Now()),c.Profile.Groups})
 return string(b)
}
func(c *Client)SummaryJSON()string{
 if c.lab!=nil{return c.rev1LabJSON(c.lab.SummaryJSON())}
 b,_:=json.Marshal(struct{Stats;GroupCount int `json:"group_count"`;Resolvers []scheduler.PathSnapshot `json:"resolvers"`;Debug bool `json:"debug_enabled"`}{c.Stats(),len(c.Profile.Groups),c.controller.Snapshot(time.Now()).Paths,c.DiagnosticsEnabled()})
 return string(b)
}
func(c *Client)SetDiagnostics(enabled bool){c.diagnostics.Store(enabled);if c.lab!=nil{c.lab.SetDiagnostics(enabled)}}
func(c *Client)DiagnosticsEnabled()bool{return c.diagnostics.Load()}

func(c *Client)pathTXT(endpoint string)int{
 n:=c.Profile.ResolverSettings[endpoint].TXTBytes
 if n==0{n=v2MaxTXT};return n
}
func(c *Client)attempt(w *packetWork,a scheduler.Admission,out chan<- attemptResult){
 timeout:=min(time.Duration(c.Profile.TimeoutMS)*time.Millisecond,max(150*time.Millisecond,a.RTO))
 ctx,cancel:=context.WithTimeout(c.ctx,timeout);defer cancel()
 start:=time.Now();c.queries.Add(1)
 r,e:=c.physicalDNS(ctx,w.query,a.Endpoint,a.Network)
 o:=scheduler.Observation{RTT:time.Since(start),UpWire:w.query.Len()+64}
 var packet []byte
 if r!=nil{
  o.DownWire=r.Len()+64;o.Truncated=matchedTruncation(w.query,r)
  if e==nil{packet,e=v2ParseReply(w.query,r)}
 }
 if e==nil&&len(packet)==0{e=errV2DNS}
 out<-attemptResult{work:w,admission:a,packet:packet,observation:o,err:e}
}
func(c *Client)finish(r attemptResult,success,useful bool){
 r.observation.Success=success;r.observation.Useful=useful
 if success{c.replies.Add(1)}
 _ = c.controller.Complete(r.admission.ID,time.Now(),r.observation)
}
func(c *Client)launch(w *packetWork,as []scheduler.Admission,out chan<- attemptResult){
 w.remaining=len(as);w.pair=[2]string{}
 for i,a:=range as{w.pair[i]=a.Endpoint;go c.attempt(w,a,out)}
}
func(c *Client)acquire(ctx context.Context,foreground bool,exclude [2]string)([]scheduler.Admission,error){
 for{
  if e:=ctx.Err();e!=nil{return nil,e}
  if e:=c.ctx.Err();e!=nil{return nil,e}
  a,next,e:=c.tryAdmission(time.Now(),foreground,exclude)
  if e==nil{return a,nil}
  if !errors.Is(e,scheduler.ErrBusy){return nil,e}
  d:=10*time.Millisecond
  if !next.IsZero(){d=max(time.Millisecond,min(100*time.Millisecond,time.Until(next)))}
  timer:=time.NewTimer(d)
  select{case <-timer.C:case <-ctx.Done():timer.Stop();return nil,ctx.Err();case <-c.ctx.Done():timer.Stop();return nil,net.ErrClosed}
 }
}
func pairMTU(as []scheduler.Admission)int{
 mtu:=1232;for _,a:=range as{mtu=min(mtu,a.MTU)};return mtu
}

// The first authenticated welcome wins; late physical attempts are drained
// independently and never cause a second session or a logical retry.
func(c *Client)handshake(ctx context.Context)(session.Keys,error){
 label,packet,accept,e:=clientHello(c.Profile,time.Now());if e!=nil{return session.Keys{},e}
 var failed [2]string
 for retry:=0;retry<=maxPacketRetries;retry++{
  as,e:=c.acquire(ctx,true,failed);if e!=nil{return session.Keys{},e}
  q,e:=v2Query(label,packet,c.Profile.Domain,pairMTU(as))
  if e!=nil{for _,a:=range as{_ = c.controller.Complete(a.ID,time.Now(),scheduler.Observation{})};return session.Keys{},e}
  w:=&packetWork{query:q};out:=make(chan attemptResult,len(as));c.launch(w,as,out)
  for i:=0;i<len(as);i++{
   select{
   case r:=<-out:
    keys,err:=accept(r.packet)
    ok:=r.err==nil&&err==nil
    c.finish(r,ok,false)
    if ok{
     remaining:=len(as)-i-1
     winner:=r.packet
     go func(){for range remaining{late:=<-out;c.finish(late,late.err==nil&&bytes.Equal(late.packet,winner),false)}}()
     return keys,nil
    }
   case <-ctx.Done():
    remaining:=len(as)-i
    go func(){for range remaining{late:=<-out;_,e:=accept(late.packet);c.finish(late,late.err==nil&&e==nil,false)}}()
    return session.Keys{},ctx.Err()
   case <-c.ctx.Done():
    remaining:=len(as)-i
    go func(){for range remaining{late:=<-out;c.abandon(late)}}()
    return session.Keys{},net.ErrClosed
   }
  }
  failed=w.pair
  if failed[1]!=""{c.controller.PairFailed(time.Now(),failed[0],failed[1])}
 }
 return session.Keys{},fmt.Errorf("authentication failed on all admitted paths")
}
func(c *Client)getSession(ctx context.Context)(*clientSession,error){
 for{
  if e:=ctx.Err();e!=nil{return nil,e}
  if e:=c.ctx.Err();e!=nil{return nil,e}
  c.mu.Lock()
  if s:=c.active;s!=nil&&s.mux.Context().Err()==nil{
   c.mu.Unlock();return s,nil
  }
  if wait:=c.connecting;wait!=nil{
   c.mu.Unlock()
   select{case <-wait:continue;case <-ctx.Done():return nil,ctx.Err();case <-c.ctx.Done():return nil,net.ErrClosed}
  }
  wait:=make(chan struct{});c.connecting=wait;c.mu.Unlock()
  keys,e:=c.handshake(ctx)
  var s *clientSession
  if e==nil{
   sender,err:=wire.NewSender(keys.Send);if err!=nil{e=err}else{
    receiver,err:=wire.NewReceiver(keys.Receive);if err!=nil{e=err}else{
     s=&clientSession{mux:session.NewMuxWithAccounting(c.ctx,false,nil,nil,nil,&c.account),send:sender,receive:receiver,ready:make(chan struct{}),created:time.Now()}
    }
   }
  }
  c.mu.Lock()
  if e==nil&&c.ctx.Err()!=nil{e=net.ErrClosed;s.mux.Close();s=nil}
  if e==nil{c.updateSendBudget(s);c.active=s;go c.run(s)}
  c.connecting=nil;close(wait);c.mu.Unlock()
  return s,e
 }
}
func(c *Client)waitReady(ctx context.Context,s *clientSession)error{
 select{
 case <-s.ready:if s.mux.Context().Err()!=nil{return net.ErrClosed};return nil
 case <-s.mux.Context().Done():return net.ErrClosed
 case <-ctx.Done():return ctx.Err()
 }
}
func(c *Client)Probe(ctx context.Context)error{
 if c.lab!=nil{return c.lab.Probe(ctx)}
 s,e:=c.getSession(ctx);if e!=nil{return e};return c.waitReady(ctx,s)
}
func(c *Client)newWork(s *clientSession,as []scheduler.Admission,foreground,probe bool,now time.Time)(*packetWork,error){
 mtu,txt:=pairMTU(as),v2MaxTXT
 for _,a:=range as{txt=min(txt,c.pathTXT(a.Endpoint))}
 room:=c.uploadSize
 if txt<v2MaxTXT{room-=3}
 // Ranges remain outstanding while the two physical attempts and the
 // bounded exact-packet recovery are unresolved.
 payload:=s.mux.Build(room,now,reliabilityDeadline(as,time.Duration(c.Profile.TimeoutMS)*time.Millisecond),false)
 plaintext:=payload
 if txt<v2MaxTXT{plaintext=v2LimitPrefix(payload,base64.RawStdEncoding.DecodedLen(txt))}
 packet,e:=s.send.Seal(plaintext);if e!=nil{return nil,e}
 label:=v2DataLabel;if c.Profile.ProtocolVersion==3{label=v3DataLabel}
 q,e:=v2Query(label,packet,c.Profile.Domain,mtu);if e!=nil{return nil,e}
 return &packetWork{query:q,packet:packet,payload:payload,foreground:foreground||len(payload)>0,probe:probe,created:now,mtu:mtu,txtLimit:txt},nil
}

// Admission deadlines are authoritative; this only controls when we recheck.
// A positive floor prevents a busy loop on already elapsed deadlines.
func admissionWakeDelay(now,next time.Time,fallback time.Duration,precise bool)time.Duration{
 if next.IsZero(){return fallback}
 floor:=time.Millisecond
 if precise{floor=50*time.Microsecond}
 return max(floor,min(fallback,next.Sub(now)))
}

// Server replies carry an authenticated, strictly increasing packet sequence.
// An older reply can still deliver valid frames, but cannot overwrite a
// newer demand hint. No extra wire field or exchange is introduced.
type remoteDemand struct{ seen bool; seq uint32; more bool }
func(d *remoteDemand)update(seq uint32,more bool)bool{
 if d.seen&&seq<=d.seq{return false}
 d.seen=true;d.seq=seq;d.more=more;return true
}

// Use the measured admission window to bound application-side upload
// backlog. Four flights provide room for producers and ACK scheduling;
// two payloads per live stream are reserved independently for short work.
// This does not change traffic admission, retransmission or receive credit.
func(c *Client)updateSendBudget(s *clientSession){
 if c.Profile.ProtocolVersion!=3{return}
 payload:=max(1,c.uploadSize)
 s.mux.SetSendBudget(4*max(1,c.controller.AdmissionWindow())*payload,2*payload)
}

func(c *Client)run(s *clientSession){
 out:=make(chan attemptResult,c.Profile.MaxFlight)
 var retry []*packetWork
 physical,polls:=0,0
 ready,remoteMore:=false,false
 var demand remoteDemand
 rev3:=c.Profile.ProtocolVersion==3
 lastGood:=time.Now()
 var busySince time.Time
 lastSend:=time.Time{}
 nextPoll:=time.Time{}
 idlePoll:=20*time.Millisecond
 timer:=time.NewTimer(time.Hour)
 timer.Stop()
 defer timer.Stop()
 defer func(){
  s.mux.Close()
  // The next session may start while old physical attempts expire. Retain
  // their admission leases until actual completion; no old frame is applied.
  for physical>0{r:=<-out;physical--;c.abandon(r)}
 }()
 handle:=func(r attemptResult){
  physical--
  w:=r.work;w.remaining--
  now:=time.Now()
  if w.winner!=nil{
   ok:=r.err==nil&&bytes.Equal(r.packet,w.winner)
   if ok{c.duplicates.Add(1);r.observation.PathUseful=w.useful}
   c.finish(r,ok,false)
   return
  }
  success,useful:=false,false
  if r.err==nil{
   plain,e:=s.receive.OpenBound(r.packet,packetBinding(w.packet,c.Profile.ProtocolVersion==3))
   if e==nil{
    applied,e:=s.mux.Apply(plain,now)
    if e==nil{
     success=true;useful=applied.Data||applied.Acked>0
     w.winner=r.packet;w.useful=useful
     c.logicalDelivered.Add(1);lastGood=now
     c.acked.Add(applied.Acked);c.consumed.Add(applied.Consumed)
     if applied.Acked>0||applied.Consumed>0{c.lastUploadProgress.Store(now.UnixNano())}
     if rev3{
      // OpenBound above has already authenticated this header and binding.
      seq:=binary.BigEndian.Uint32(r.packet[wire.V3HeaderSize-4:wire.V3HeaderSize])
      if !demand.update(seq,applied.More){c.staleRemoteHints.Add(1)}
      remoteMore=demand.more
     }else{remoteMore=applied.More}
     if useful||remoteMore{idlePoll=20*time.Millisecond;nextPoll=now}else{idlePoll=min(200*time.Millisecond,idlePoll+10*time.Millisecond);nextPoll=now.Add(idlePoll)}
     if !w.foreground{polls--}
     if !ready{ready=true;close(s.ready)}
    }else{s.mux.Close()}
   }
  }
  c.finish(r,success,useful)
  c.updateSendBudget(s)
  if success||w.remaining>0{return}
  if !w.foreground{polls--}
  if w.pair[1]!=""{c.controller.PairFailed(now,w.pair[0],w.pair[1])}
  // Only an entirely unsuccessful logical race is eligible for one exact
  // retransmission. Idle polls are expendable; missing reliable ranges are
  // recovered by the mux rather than unbounded packet replays.
  if w.retries<maxPacketRetries&&(w.foreground||w.probe)&&now.Sub(w.created)<4*time.Second{
   if rev3&&!w.probe&&!s.mux.NeedsPacketRecovery(w.payload){
    c.obsoleteRetries.Add(1);c.failedPackets.Add(1)
   }else{retry=append(retry,w)}
  }else{
   c.failedPackets.Add(1)
   s.mux.PacketFailed(w.payload,now)
  }
 }
 for{
  if c.ctx.Err()!=nil||s.mux.Context().Err()!=nil{return}
  now:=time.Now()
  if !ready||s.mux.Pending(){
   if busySince.IsZero(){busySince=now}
   if now.Sub(maxTime(lastGood,busySince))>20*time.Second{return}
  }else{busySince=time.Time{}}
  if now.Sub(s.created)>23*time.Hour{return}
  // Drain completed replies before sending another logical packet.
  select{case r:=<-out:handle(r);continue;default:}
  for len(retry)>0&&now.Sub(retry[0].created)>=4*time.Second{
   w:=retry[0];retry=retry[1:];c.failedPackets.Add(1);s.mux.PacketFailed(w.payload,now)
  }
  // A queued exact retry may have become obsolete while waiting for credit.
  for rev3&&len(retry)>0&&!retry[0].probe&&!s.mux.NeedsPacketRecovery(retry[0].payload){
   retry=retry[1:];c.obsoleteRetries.Add(1);c.failedPackets.Add(1)
  }
  foreground:=s.mux.HasSend(now)
  wantPoll:=c.controller.InitialSamplesPending()||(!ready&&polls==0)||(s.mux.Pending()&&(remoteMore||polls==0&&!now.Before(nextPoll)))||now.Sub(lastSend)>30*time.Second&&polls==0
  var next time.Time
  if len(retry)>0||foreground||wantPoll{
   var w *packetWork
   var excluded [2]string
   if len(retry)>0{w=retry[0];excluded=w.pair;foreground=true}
   as,when,e:=c.tryAdmission(now,foreground,excluded)
   next=when
   if e==nil{
    if w!=nil{
     retry=retry[1:]
     compatible:=true
     for _,a:=range as{if a.MTU<w.mtu||c.pathTXT(a.Endpoint)<w.txtLimit{compatible=false}}
     if !compatible{
      for _,a:=range as{_ = c.controller.Complete(a.ID,now,scheduler.Observation{Skipped:true})}
      c.failedPackets.Add(1);s.mux.PacketFailed(w.payload,now);continue
     }
     w.retries++;c.packetRetries.Add(1)
    }else{
     w,e=c.newWork(s,as,foreground,!ready,now)
     if e!=nil{
      for _,a:=range as{_ = c.controller.Complete(a.ID,now,scheduler.Observation{Skipped:true})}
      return
     }
     c.logicalSent.Add(1)
     c.logicalFrameBytes.Add(uint64(len(w.payload)));if len(w.payload)==0{c.emptyLogicalPackets.Add(1)}
    }
    if !w.foreground{polls++}
    physical+=len(as);lastSend=now
    c.launch(w,as,out);continue
   }
   if !errors.Is(e,scheduler.ErrBusy){return}
  }
  delay:=20*time.Millisecond
  if !s.mux.Pending()&&ready&&physical==0&&len(retry)==0&&!c.controller.InitialSamplesPending(){delay=time.Second}
  delay=admissionWakeDelay(time.Now(),next,delay,c.Profile.ProtocolVersion==3)
  timer.Reset(delay)
  select{
  case <-timer.C:
  case r:=<-out:timer.Stop();handle(r)
  case <-s.mux.Wake():timer.Stop()
  case <-s.mux.Context().Done():timer.Stop();return
  case <-c.ctx.Done():timer.Stop();return
  }
 }
}

func(c *Client)DialContext(ctx context.Context,network,address string)(net.Conn,error){
 host,portText,e:=net.SplitHostPort(address);if e!=nil{return nil,e}
 port,e:=strconv.Atoi(portText);if e!=nil{return nil,e}
 if c.lab!=nil&&!rc9Loopback(address){return nil,fmt.Errorf("RC9 lab destination must be loopback")}
 switch c.route(host,port,network){
 case "block":return nil,errors.New("blocked by routing rule")
 case "direct":return c.dialer.DialContext(ctx,network,address)
 }
 if c.lab!=nil{return c.lab.DialContext(ctx,network,address)}
 header,e:=v2OpenHeader(network,address);if e!=nil{return nil,e}
 s,e:=c.getSession(ctx);if e!=nil{return nil,e}
 if e=c.waitReady(ctx,s);e!=nil{return nil,e}
 st,e:=s.mux.Open();if e!=nil{return nil,e}
 if deadline,ok:=ctx.Deadline();ok{_ = st.SetDeadline(deadline)}
 stop:=context.AfterFunc(ctx,st.Abort)
 if e=writeFull(st,header);e==nil{
  var status [1]byte;_,e=io.ReadFull(st,status[:])
  if e==nil&&status[0]!=0{e=errors.New("destination connection failed")}
 }
 if !stop()&&e==nil{e=ctx.Err()}
 if e!=nil{st.Abort();return nil,e}
 _ = st.SetDeadline(time.Time{})
 var conn net.Conn=st
 if network=="udp"{conn=st.Datagrams()}
 return &countedConn{Conn:conn,c:c},nil
}
type countedConn struct{net.Conn;c *Client}
func(s *countedConn)Read(b []byte)(int,error){n,e:=s.Conn.Read(b);s.c.downloaded.Add(uint64(n));return n,e}
func(s *countedConn)Write(b []byte)(int,error){n,e:=s.Conn.Write(b);s.c.uploaded.Add(uint64(n));return n,e}
func(s *countedConn)CloseWrite()error{
 if cw,ok:=s.Conn.(interface{CloseWrite()error});ok{return cw.CloseWrite()};return net.ErrClosed
}
type ResolverHealth struct{
 Endpoint string `json:"endpoint"`
 Transport string `json:"transport"`
 RTTMS float64 `json:"rtt_ms"`
 Healthy bool `json:"healthy"`
 Error string `json:"last_error,omitempty"`
}
func(c *Client)healthSnapshot()[]ResolverHealth{
 rows:=c.controller.Snapshot(time.Now()).Paths
 out:=make([]ResolverHealth,0,len(rows))
 for _,r:=range rows{out=append(out,ResolverHealth{Endpoint:r.Endpoint,Transport:r.Transport,RTTMS:r.RTTMS,Healthy:r.Reachable})}
 return out
}
// TestLatency makes one authenticated, read-only exchange per explicit
// endpoint. At most four diagnostic operations can be in flight, and the
// existing profile ceilings bound their issue rate. No transport session
// or destination stream is created.
func(c *Client)TestLatency(ctx context.Context,emit func(ResolverHealth)){
 endpoints:=c.Profile.ResolverPool()
 jobs:=make(chan string)
 results:=make(chan ResolverHealth,min(4,len(endpoints)))
 workers:=min(4,len(endpoints),c.Profile.MaxFlight)
 var wg sync.WaitGroup
 for range workers{
  wg.Add(1)
  go func(){
   defer wg.Done()
   for ep:=range jobs{
    h:=c.Diagnostic(ctx,ep)
    select{case results<-h:case <-ctx.Done():return}
   }
  }()
 }
 go func(){
  defer close(jobs)
  interval:=time.Second/time.Duration(max(1,min(c.Profile.MaxQPS,c.Profile.PathQPS,4)))
  timer:=time.NewTicker(interval);defer timer.Stop()
  for i,ep:=range endpoints{
   if i>0{select{case <-timer.C:case <-ctx.Done():return}}
   select{case jobs<-ep:case <-ctx.Done():return}
  }
 }()
 go func(){wg.Wait();close(results)}()
 for h:=range results{if emit!=nil&&ctx.Err()==nil{emit(h)}}
}

func(c *Client)Diagnostic(ctx context.Context,ep string)ResolverHealth{
 h:=ResolverHealth{Endpoint:ep,Transport:"udp"}
 settings:=c.Profile.ResolverSettings[ep]
 if settings.Transport=="tcp"{h.Transport="tcp"}
 mtu:=settings.MTU;if mtu==0{mtu=1232}
 q,verify,e:=diagnosticQuery(c.Profile,mtu,time.Now())
 if e!=nil{h.Error=e.Error();return h}
 ctx,cancel:=context.WithTimeout(ctx,time.Duration(c.Profile.TimeoutMS)*time.Millisecond)
 defer cancel()
 start:=time.Now()
 r,e:=c.physicalDNS(ctx,q,ep,h.Transport)
 if e==nil{
  var reply []byte
  reply,e=v2ParseReply(q,r)
  if e==nil&&!verify(reply){e=session.ErrHandshake}
 }
 if e!=nil{h.Error=e.Error();return h}
 h.Healthy=true;h.RTTMS=float64(time.Since(start))/float64(time.Millisecond)
 return h
}
func(c *Client)raceWidth()int{
 if c.Profile.RaceResolvers{return 2};return 1
}
func(c *Client)tryAdmission(now time.Time,foreground bool,exclude [2]string)([]scheduler.Admission,time.Time,error){
 if c.Profile.RaceResolvers{return c.controller.TryRace(now,foreground,exclude)}
 a,when,e:=c.controller.Try(now,foreground)
 if e!=nil{return nil,when,e}
 return []scheduler.Admission{a},when,nil
}

func maxTime(a,b time.Time)time.Time{if a.After(b){return a};return b}

func(c *Client)abandon(r attemptResult){
 c.abandoned.Add(1)
 r.observation.Abandoned=true
 _=c.controller.Complete(r.admission.ID,time.Now(),r.observation)
}

// Leave time for both the original physical exchange and the bounded retry.
// This does not change the physical admission or request-rate ceilings.
func reliabilityDeadline(as []scheduler.Admission,timeout time.Duration)time.Duration{
 var longest time.Duration
 for _,a:=range as{longest=max(longest,min(timeout,max(150*time.Millisecond,a.RTO)))}
 return min(5*time.Second,max(time.Second,2*longest+250*time.Millisecond))
}
