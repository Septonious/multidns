package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
 "errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

 rev1lab "github.com/Septonious/multidns/internal/rev1lab"
	"github.com/Septonious/multidns/transport/v2/session"
	"github.com/Septonious/multidns/transport/v2/wire"
	"github.com/Septonious/multidns/transport/v3/identity"
	"github.com/miekg/dns"
)

const (
	v2MaxSessions = 64
	v2MaxServerStreams = 512
	v2SessionIdle = 5*time.Minute
	v2EmptySessionIdle = 60*time.Second
	v2SessionLifetime = 24*time.Hour
	v2ReplayCache = 1024
)

type v2HelloRecord struct {
	slot uint16
	request [32]byte
	welcome []byte
	expires time.Time
}
type v2CachedReply struct {
	valid bool
	seq uint32
	request [32]byte
	packet []byte
}
type v2ServerSession struct {
	mu sync.Mutex
	slots chan struct{}
	mux *session.Mux
 lab *rev1lab.LabServer
 labPending map[uint32]*rc9PendingReply
	send *wire.Sender
	receive *wire.Receiver
	receiveLimit int
 helloNonce [16]byte
 identity identity.Header
	created time.Time
	last atomic.Int64
	closed atomic.Bool
	cache [v2ReplayCache]v2CachedReply
}
func(s *v2ServerSession)close(){
	if s.closed.CompareAndSwap(false,true){s.mux.Close();if s.lab!=nil{s.lab.Close()}}
}
type v2Server struct {
	domain,key string
 users map[identity.UserID]identity.Credential
	ctx context.Context
	cancel context.CancelFunc
	mu sync.Mutex
	sessions map[uint16]*v2ServerSession
	hellos map[[16]byte]v2HelloRecord
	nextSlot uint16
 lastAdmissionLog time.Time
	slots,streamSlots chan struct{}
 account session.Accounting
 destinationTCPWritten,destinationTCPRead,destinationErrors atomic.Uint64
 destinationDialErrors,destinationBridgeErrors,streamBridgeErrors,bridgeCancelled,bridgeCompleted atomic.Uint64
}
func newV2Server(domain,key string)*v2Server{
	ctx,cancel:=context.WithCancel(context.Background())
	return &v2Server{domain:domain,key:key,ctx:ctx,cancel:cancel,
		sessions:map[uint16]*v2ServerSession{},hellos:map[[16]byte]v2HelloRecord{},
		slots:make(chan struct{},256),streamSlots:make(chan struct{},v2MaxServerStreams)}
}
func(s *v2Server)prune(now time.Time){
	for slot,v:=range s.sessions{
  // Do not reclaim an entry in the middle of an authenticated exchange.
  // exchange never acquires the server table lock while holding v.mu.
  if !v.mu.TryLock(){continue}
  v.mux.Sweep(now)
  age:=now.Sub(time.Unix(0,v.last.Load()))
  if v.closed.Load()||now.Sub(v.created)>v2SessionLifetime||
   (len(v.slots)==0&&(age>v2SessionIdle||age>v2EmptySessionIdle&&v.lab==nil&&!v.mux.Pending())){
   delete(s.sessions,slot)
   v.close()
  }
  v.mu.Unlock()
	}
	for nonce,h:=range s.hellos{if !now.Before(h.expires){delete(s.hellos,nonce)}}
}
func(s *v2Server)cleanup(ctx context.Context){
	t:=time.NewTicker(30*time.Second);defer t.Stop()
	for{
		select{
		case <-ctx.Done():
			s.cancel();s.mu.Lock()
			for _,v:=range s.sessions{v.close()}
			clear(s.sessions);clear(s.hellos);s.mu.Unlock();return
		case now:=<-t.C:
			s.mu.Lock();s.prune(now);sessions,streams:=len(s.sessions),len(s.streamSlots);s.mu.Unlock()
 a:=s.account.Snapshot()
 if sessions>0||streams>0{
  log.Printf("multidns health: sessions=%d streams=%d destination_tcp_written_bytes=%d destination_tcp_read_bytes=%d destination_errors=%d retired_without_cumulative_ack_bytes=%d destination_dial_errors=%d destination_bridge_errors=%d stream_bridge_errors=%d bridge_cancelled=%d bridge_completed=%d protocol_stream_resets=%d",sessions,streams,s.destinationTCPWritten.Load(),s.destinationTCPRead.Load(),s.destinationErrors.Load(),a.RetiredUnacked,s.destinationDialErrors.Load(),s.destinationBridgeErrors.Load(),s.streamBridgeErrors.Load(),s.bridgeCancelled.Load(),s.bridgeCompleted.Load(),a.ProtocolResets)
 }
		}
	}
}
func(s *v2Server)hello(packet []byte,now time.Time)([]byte,error){
	h,e:=session.ParseHello(s.key,s.domain,packet,now)
	if e!=nil{return nil,e}
	return s.acceptHello(packet,now,h.Nonce,identity.Header{},h.Receive,func(slot uint16)([]byte,session.Keys,error){return session.NewWelcome(s.key,s.domain,h,slot)})
}
func(s *v2Server)acceptHello(packet []byte,now time.Time,nonce [16]byte,id identity.Header,receive uint16,welcome func(uint16)([]byte,session.Keys,error))([]byte,error){
 digest:=sha256.Sum256(packet)
	s.mu.Lock();defer s.mu.Unlock()
	if s.ctx.Err()!=nil{return nil,net.ErrClosed}
	s.prune(now)
	if r,ok:=s.hellos[nonce];ok{
		if r.request!=digest||s.sessions[r.slot]==nil||s.sessions[r.slot].closed.Load()||s.sessions[r.slot].helloNonce!=nonce||s.sessions[r.slot].identity!=id{return nil,session.ErrHandshake}
		return r.welcome,nil
	}
	if id.Valid(){for _,v:=range s.sessions{if v.identity==id{return nil,session.ErrHandshake}}}
	if len(s.sessions)>=v2MaxSessions||len(s.hellos)>=2048{
 if now.Sub(s.lastAdmissionLog)>=10*time.Second{
  log.Printf("multidns session admission refused: sessions=%d/%d handshakes=%d streams=%d",len(s.sessions),v2MaxSessions,len(s.hellos),len(s.streamSlots));s.lastAdmissionLog=now
 }
 return nil,session.ErrStreamLimit
 }
	var slot uint16
	for range 65535 {
		s.nextSlot++;if s.nextSlot==0{s.nextSlot++}
		if s.sessions[s.nextSlot]==nil{slot=s.nextSlot;break}
	}
	if slot==0{return nil,session.ErrStreamLimit}
	w,keys,e:=welcome(slot);if e!=nil{return nil,e}
	sender,e:=wire.NewSender(keys.Send);if e!=nil{return nil,e}
	receiver,e:=wire.NewReceiver(keys.Receive);if e!=nil{return nil,e}
	m:=session.NewMuxWithAccounting(s.ctx,true,func()bool{
		select{case s.streamSlots<-struct{}{}:return true;default:return false}
	},func(){<-s.streamSlots},s.openStream,&s.account)
	v:=&v2ServerSession{slots:make(chan struct{},16),mux:m,send:sender,receive:receiver,
		receiveLimit:int(receive),helloNonce:nonce,identity:id,created:now}
 if s.domain==RC9LabDomain{v.lab,e=rev1lab.NewLabServer(s.ctx,rc9ReadMax);if e!=nil{m.Close();return nil,e}}
	v.last.Store(now.UnixNano());s.sessions[slot]=v
	s.hellos[nonce]=v2HelloRecord{slot:slot,request:digest,welcome:w,expires:now.Add(181*time.Second)}
	return w,nil
}
func(s *v2Server)exchange(req *dns.Msg,packet []byte,now time.Time)([]byte,error){
	rev3:=s.users!=nil
 overhead:=wire.Overhead;if rev3{overhead=wire.V3Overhead}
 if len(packet)<overhead{return nil,errV2DNS}
 seq:=binary.BigEndian.Uint32(packetBinding(packet,rev3))
 var v *v2ServerSession
 if rev3{
  id,e:=identity.ParseHeader(packet[:identity.HeaderSize]);if e!=nil{return nil,errV2DNS}
  s.mu.Lock();for _,candidate:=range s.sessions{if candidate.identity==id{v=candidate;break}};s.mu.Unlock()
 }else{slot:=binary.BigEndian.Uint16(packet[:2]);s.mu.Lock();v=s.sessions[slot];s.mu.Unlock()}
	if v==nil||v.closed.Load(){return nil,errV2DNS}
	select{case v.slots<-struct{}{}:defer func(){<-v.slots}();default:return nil,errV2DNS}
 if v.lab!=nil{return v.exchangeRev1Lab(req,packet,now)}
	v.mu.Lock();defer v.mu.Unlock()
	if v.closed.Load()||now.Sub(v.created)>v2SessionLifetime||
		now.Sub(time.Unix(0,v.last.Load()))>v2SessionIdle{return nil,errV2DNS}
	digest:=sha256.Sum256(packet)
	cached:=&v.cache[seq%v2ReplayCache]
	if cached.valid&&cached.seq==seq{
		if cached.request!=digest{return nil,errV2DNS}
		return cached.packet,nil
	}
	plain,e:=v.receive.Open(packet);if e!=nil{return nil,e}
	frames,limit,e:=v2SplitLimit(plain);if e!=nil{return nil,e}
	room:=v2ReplyCapacity(req,v2DNSLimit(req),v2MaxTXT,min(limit,v.receiveLimit))
	if room<overhead{return nil,errV2DNS}
	if _,e=v.mux.Apply(frames,now);e!=nil{v.close();return nil,e}
	// The server cannot measure recursive path RTT directly. A conservative
	// retransmission floor avoids replacing real ACK feedback with guesses.
	payload:=v.mux.Build(room-overhead,now,500*time.Millisecond,true)
	reply,e:=v.send.SealBound(payload,packetBinding(packet,rev3));if e!=nil{v.close();return nil,e}
	*cached=v2CachedReply{valid:true,seq:seq,request:digest,packet:reply}
	v.last.Store(now.UnixNano())
	return reply,nil
}
func(s *v2Server)serve(w dns.ResponseWriter,m *dns.Msg,kind string){
	refuse:=func(){r:=new(dns.Msg);r.SetRcode(m,dns.RcodeRefused);_ = w.WriteMsg(r)}
	select{case s.slots<-struct{}{}:defer func(){<-s.slots}();default:refuse();return}
	packet,e:=v2Extract(m,s.domain,kind)
	if e!=nil{refuse();return}
	var reply []byte
	switch kind{
 case v2DiagnosticLabel:reply,e=session.DiagnosticReply(s.key,s.domain,packet,time.Now())
 case v2HelloLabel:reply,e=s.hello(packet,time.Now())
 case v3HelloLabel:reply,e=s.helloV3(packet,time.Now())
 case v3DiagnosticLabel:reply,e=s.diagnosticV3(packet,time.Now())
 default:reply,e=s.exchange(m,packet,time.Now())
 }
	if e!=nil{refuse();return}
	r:=v2Reply(m,reply)
	if _,udp:=w.RemoteAddr().(*net.UDPAddr);udp{r.Truncate(v2DNSLimit(m))}
	_ = w.WriteMsg(r)
}

// Open metadata is a reliable stream prefix, allowing long destination names
// to cross more than one query without adding a fixed OPEN field to DATA.
func v2OpenHeader(network,address string)([]byte,error){
	if len(address)==0||len(address)>300{return nil,fmt.Errorf("v2 address length")}
	kind:=byte(1)
	if network=="udp"{kind=2}else if network!="tcp"{return nil,fmt.Errorf("unsupported network")}
	return append([]byte{kind,byte(len(address)>>8),byte(len(address))},[]byte(address)...),nil
}
func readV2Open(r io.Reader)(string,string,error){
	var h [3]byte
	if _,e:=io.ReadFull(r,h[:]);e!=nil{return "","",e}
	n:=int(binary.BigEndian.Uint16(h[1:]))
	if n==0||n>300||(h[0]!=1&&h[0]!=2){return "","",errV2DNS}
	b:=make([]byte,n);if _,e:=io.ReadFull(r,b);e!=nil{return "","",e}
	if bytes.IndexByte(b,0)>=0{return "","",errV2DNS}
	host,port,e:=net.SplitHostPort(string(b));if e!=nil||host==""{return "","",errV2DNS}
	p,e:=strconv.Atoi(port);if e!=nil||p<1||p>65535{return "","",errV2DNS}
	network:="tcp";if h[0]==2{network="udp"}
	return network,string(b),nil
}
func rejectV2Stream(st *session.Stream){
	_ = st.SetDeadline(time.Now().Add(10*time.Second))
	_,_=st.Write([]byte{1})
	_ = st.CloseWrite()
	// Give the peer an opportunity to receive the error and reset the stream.
	_,_=io.Copy(io.Discard,st)
	st.Abort()
}
func(s *v2Server)openStream(st *session.Stream){
	_ = st.SetDeadline(time.Now().Add(15*time.Second))
	network,address,e:=readV2Open(st)
	if e!=nil{rejectV2Stream(st);return}
	ctx,cancel:=context.WithTimeout(st.Context(),10*time.Second)
	d:=net.Dialer{Timeout:10*time.Second}
	dest,e:=d.DialContext(ctx,network,address);cancel()
	if e!=nil{if st.Context().Err()!=nil{s.bridgeCancelled.Add(1)}else{s.destinationDialErrors.Add(1);s.destinationErrors.Add(1)};rejectV2Stream(st);return}
	defer dest.Close()
	stop:=context.AfterFunc(st.Context(),func(){dest.Close()});defer stop()
	_ = st.SetDeadline(time.Time{})
	var dc *session.DatagramConn
	if network=="udp"{dc=st.Datagrams()}
	if _,e=st.Write([]byte{0});e!=nil{st.Abort();return}
	if dc!=nil{
		v2UDPBridge(dc,dest)
		st.Abort();return
	}
 s.bridgeTCP(st,dest)
}

// A destination-side error is explicitly tagged at the socket boundary.
// EOF remains EOF so io.Copy can complete a normal half-close.
type destinationIOError struct{err error}
func(e destinationIOError)Error()string{return e.err.Error()}
func(e destinationIOError)Unwrap()error{return e.err}

func(s *v2Server)bridgeTCP(st *session.Stream,dest net.Conn){
 stop:=context.AfterFunc(st.Context(),func(){dest.Close()})
 defer stop()
 defer dest.Close()
 done:=make(chan error,2)
 go func(){
  _,e:=io.Copy(destinationWriter{dest,&s.destinationTCPWritten},st)
  if e==nil{
   if cw,ok:=dest.(interface{CloseWrite()error});ok{
    if err:=cw.CloseWrite();err!=nil{e=destinationIOError{err}}
   }
  }
  done<-e
 }()
 go func(){
  _,e:=io.Copy(st,destinationReader{dest,&s.destinationTCPRead})
  if e==nil{e=st.CloseWrite()}
  done<-e
 }()
 failed:=false
 for range 2{
  e:=<-done
  if e==nil||failed{continue}
  failed=true
  // Only the initiating failure is classified. Closing the other worker
  // can cause a second error which is not an independent failure.
  var d destinationIOError
  switch{
  case st.Context().Err()!=nil:
   s.bridgeCancelled.Add(1)
  case errors.As(e,&d):
   s.destinationErrors.Add(1);s.destinationBridgeErrors.Add(1)
  default:
   s.streamBridgeErrors.Add(1)
  }
  st.Abort()
  dest.Close()
 }
 if !failed{s.bridgeCompleted.Add(1)}
 _=st.Close()
}
func v2UDPBridge(a,b net.Conn){
	done:=make(chan struct{},2)
	pump:=func(dst,src net.Conn){
		defer func(){done<-struct{}{}}()
		buf:=make([]byte,65507)
		for{
			_ = src.SetReadDeadline(time.Now().Add(2*time.Minute))
			n,e:=src.Read(buf);if e!=nil{return}
			_ = dst.SetWriteDeadline(time.Now().Add(20*time.Second))
			if _,e=dst.Write(buf[:n]);e!=nil{return}
		}
	}
	go pump(a,b);go pump(b,a)
	<-done;a.Close();b.Close();<-done
}

type destinationWriter struct{w io.Writer; total *atomic.Uint64}
func(w destinationWriter)Write(p []byte)(int,error){
 n,e:=w.w.Write(p);if n>0{w.total.Add(uint64(n))};if e!=nil{e=destinationIOError{e}}else if n!=len(p){e=destinationIOError{io.ErrShortWrite}};return n,e
}
type destinationReader struct{r io.Reader;total *atomic.Uint64}
func(r destinationReader)Read(p []byte)(int,error){
 n,e:=r.r.Read(p);if n>0{r.total.Add(uint64(n))};if e!=nil&&e!=io.EOF{e=destinationIOError{e}};return n,e
}
