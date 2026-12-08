package session

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"
)

const (
	window = 64 << 10
	maxFlightSpans = 1024
	maxReceiveSpans = 256
	maxLiveStreams = 128
)

var (
	ErrStreamLimit = errors.New("v2 stream limit reached")
	ErrReset = errors.New("v2 stream reset by peer")
	ErrProtocol = errors.New("v2 stream protocol violation")
)

type flight struct {
	interval
	due time.Time
}
type terminal struct { offset uint64; graceful bool }

// Mux owns all logical stream state. Its lock never covers network I/O.
// Server admission callbacks must be nonblocking. onStream runs outside
// the lock and may perform independent destination socket I/O.
type Mux struct {
	ctx context.Context
	cancel context.CancelFunc
	mu sync.Mutex
	closed bool
	server bool
	allow func()bool
	release func()
	onStream func(*Stream)
	streams map[uint32]*Stream
	order []uint32
	nextID uint32
	seen [8192]byte
	terminal map[uint32]terminal
	terminalOrder []uint32
	pending []frame
	cursor, controlCursor, smallRun int
	wake chan struct{}
 sendChanged chan struct{}
 sendBudget, sendReserve int
 sendBudgetWaits uint64
	account *Accounting
}

func NewMux(parent context.Context,server bool,allow func()bool,release func(),onStream func(*Stream))*Mux{
	return NewMuxWithAccounting(parent,server,allow,release,onStream,nil)
}

func NewMuxWithAccounting(parent context.Context,server bool,allow func()bool,release func(),onStream func(*Stream),account *Accounting)*Mux{
 if account==nil{account=&Accounting{}}
 ctx,cancel:=context.WithCancel(parent)
 m:=&Mux{ctx:ctx,cancel:cancel,server:server,allow:allow,release:release,onStream:onStream,
		streams:make(map[uint32]*Stream),terminal:make(map[uint32]terminal),wake:make(chan struct{},1),sendChanged:make(chan struct{}),account:account}
	go func(){<-ctx.Done();m.Close()}()
	return m
}
func(m *Mux)Context()context.Context{return m.ctx}
func(m *Mux)Wake()<-chan struct{}{return m.wake}
func(m *Mux)notify(){select{case m.wake<-struct{}{}:default:}}

// SetSendBudget bounds local application buffering without modifying the
// peer receive window, admission ledger or wire protocol. Each live stream
// has a small independent reserve so one bulk writer cannot block an
// interactive writer. Bulk storage is shared. A shrink never drops data.
func(m *Mux)SetSendBudget(bulk,reserve int){
 m.mu.Lock();defer m.mu.Unlock()
 bulk=max(1,bulk);reserve=max(1,min(window,reserve))
 if bulk==m.sendBudget&&reserve==m.sendReserve{return}
 m.sendBudget=bulk;m.sendReserve=reserve
 m.signalSendBudget()
}
func(m *Mux)signalSendBudget(){
 if m.sendBudget==0{return}
 close(m.sendChanged);m.sendChanged=make(chan struct{})
}
func(m *Mux)sharedSendUsed()int{
 n:=0
 for _,s:=range m.streams{n+=max(0,int(s.txEnd-s.txBase)-m.sendReserve)}
 return n
}
func(m *Mux)sendFree(s *Stream)int{
 pending:=int(s.txEnd-s.txBase)
 free:=window-pending
 if m.sendBudget==0{return free}
 reserve:=max(0,m.sendReserve-pending)
 shared:=max(0,m.sendBudget-m.sharedSendUsed())
 return min(free,reserve+shared)
}
func(m *Mux)seenID(id uint32)bool{return m.seen[id/8]&(1<<(id%8))!=0}
func(m *Mux)markSeen(id uint32){m.seen[id/8]|=1<<(id%8)}
func(m *Mux)newStream(id uint32)*Stream{
	if len(m.streams)>=maxLiveStreams{return nil}
	if m.server&&m.allow!=nil&&!m.allow(){return nil}
	ctx,cancel:=context.WithCancel(m.ctx)
 s:=&Stream{mux:m,id:id,ctx:ctx,cancel:cancel,changed:make(chan struct{}),tx:make([]byte,window),rx:make([]byte,window)}
 m.account.opened.Add(1)
	m.streams[id]=s;m.order=append(m.order,id);m.markSeen(id)
	return s
}

func(m *Mux)Open()(*Stream,error){
	m.mu.Lock();defer m.mu.Unlock()
	if m.closed||m.ctx.Err()!=nil{return nil,net.ErrClosed}
	if m.server||m.nextID>=maxID||len(m.streams)>=maxLiveStreams{return nil,ErrStreamLimit}
	m.nextID++
	s:=m.newStream(m.nextID)
	if s==nil{return nil,ErrStreamLimit}
	m.notify();return s,nil
}

func(m *Mux)remove(s *Stream,graceful bool){
	if m.streams[s.id]!=s{return}
	delete(m.streams,s.id)
 m.signalSendBudget()
 s.cancel()
 m.account.retired.Add(1)
 if !graceful{m.account.aborted.Add(1)}
 m.account.retiredUnacked.Add(s.txEnd-s.txBase)
 m.account.datagramRetired.Add(uint64(s.dgTxBytes))
	for i,id:=range m.order{if id==s.id{m.order=append(m.order[:i],m.order[i+1:]...);break}}
	m.terminal[s.id]=terminal{offset:s.rxFinal,graceful:graceful}
	m.terminalOrder=append(m.terminalOrder,s.id)
	if len(m.terminalOrder)>256{delete(m.terminal,m.terminalOrder[0]);m.terminalOrder=m.terminalOrder[1:]}
	if m.server&&m.release!=nil{m.release()}
	s.retired=true;s.tx=nil;s.rx=nil;s.flights=nil;s.rxRanges=nil
	s.dgTx=nil;s.dgRx=nil;s.dgParts=nil;s.signal()
}
func(m *Mux)Close(){
	m.cancel()
	m.mu.Lock();defer m.mu.Unlock()
	if m.closed{return}
	m.closed=true
	for _,s:=range m.streams{
		s.err=net.ErrClosed
		m.remove(s,false)
	}
	m.notify()
}

func(m *Mux)Streams()int{
	m.mu.Lock();defer m.mu.Unlock()
	n:=0
	for _,s:=range m.streams{if !s.appClosed&&s.err==nil{n++}}
	return n
}
func(m *Mux)Pending()bool{
	m.mu.Lock();defer m.mu.Unlock()
	return len(m.streams)>0||len(m.pending)>0
}
func(m *Mux)Exhausted()bool{
	m.mu.Lock();defer m.mu.Unlock()
	return m.nextID>=maxID
}

func(m *Mux)queue(f frame){
	for _,p:=range m.pending {if p.kind==f.kind&&p.id==f.id{return}}
	if len(m.pending)<256 {m.pending=append(m.pending,f)}
	m.notify()
}
func(m *Mux)cleanup(now time.Time){
	for _,s:=range m.streams{
		s.expireDatagrams(now)
		if s.err!=nil&&!s.resetAt.IsZero()&&now.Sub(s.resetAt)>5*time.Second{
			m.remove(s,false)
		}else if s.appClosed&&s.txFinAck&&s.rxFin&&s.rxConsumed==s.rxFinal&&!s.ackDirty{
			if s.graceAt.IsZero(){s.graceAt=now}
			if now.Sub(s.graceAt)>2*time.Second{m.remove(s,true)}
		}
	}
}

// ApplyResult is used for demand-driven session polling, not as evidence
// of application delivery or as congestion credit by itself.
type ApplyResult struct { More, Data bool; Acked, Consumed uint64 }

func(m *Mux)Apply(payload []byte,now time.Time)(ApplyResult,error){
	fs,err:=decodeFrames(payload);if err!=nil{return ApplyResult{},err}
	m.mu.Lock()
	if m.closed {m.mu.Unlock();return ApplyResult{},net.ErrClosed}
	m.cleanup(now)
	var result ApplyResult
	var opened []*Stream
	defer func(){
		m.mu.Unlock()
		for _,s:=range opened{if m.onStream!=nil{go m.onStream(s)}}
	}()
	for _,f:=range fs{
		if f.kind==moreFrame{result.More=true;continue}
		s:=m.streams[f.id]
		if s==nil{
			switch f.kind{
			case resetFrame:
				m.markSeen(f.id);m.queue(frame{kind:resetAckFrame,id:f.id});continue
			case resetAckFrame,ackFrame,creditFrame,datagramFrame:
				continue
			}
			if m.seenID(f.id){
				t:=m.terminal[f.id]
				if t.graceful&&(f.kind==finFrame&&f.offset==t.offset||
					f.kind==dataFrame&&f.offset+uint64(len(f.data))<=t.offset){
					m.queue(frame{kind:ackFrame,id:f.id,offset:t.offset,consumed:t.offset,fin:true})
				}else{m.queue(frame{kind:resetFrame,id:f.id})}
				continue
			}
			if !m.server || (f.kind!=dataFrame&&f.kind!=finFrame){
				m.queue(frame{kind:resetFrame,id:f.id});continue
			}
			s=m.newStream(f.id)
			if s==nil{
				m.markSeen(f.id);m.queue(frame{kind:resetFrame,id:f.id});continue
			}
			opened=append(opened,s)
		}
		if f.kind==resetFrame {
			s.err=ErrReset;m.account.remoteResets.Add(1);m.queue(frame{kind:resetAckFrame,id:f.id});m.remove(s,false);continue
		}
		if f.kind==resetAckFrame{
			if s.err!=nil {m.remove(s,false)}
			continue
		}
		if s.err!=nil{continue}
		switch f.kind{
		case dataFrame:
			fresh,e:=s.acceptData(f.offset,f.data)
			if e!=nil{s.mux.account.protocolResets.Add(1);s.abortLocked(e);continue}
			result.Data=result.Data||fresh
		case ackFrame:
			before, consumed:=s.txBase,s.peerConsumed
			if e:=s.acceptAck(f);e!=nil{m.account.protocolResets.Add(1);s.abortLocked(e);continue}
			result.Acked+=s.txBase-before
			result.Consumed+=s.peerConsumed-consumed
 m.account.accepted.Add(s.txBase-before)
 m.account.consumed.Add(s.peerConsumed-consumed)
		case finFrame:
			if f.offset<s.rxContig||f.offset>s.rxConsumed+window||
				(s.rxFin&&s.rxFinal!=f.offset)||
				(len(s.rxRanges)>0&&s.rxRanges[len(s.rxRanges)-1].end>f.offset){m.account.protocolResets.Add(1);s.abortLocked(ErrProtocol);continue}
			s.rxFin=true;s.rxFinal=f.offset;s.ackDirty=true;s.signal()
		case creditFrame:
			s.ackDirty=true;s.signal()
		case datagramFrame:
			if s.dgEnabled {result.Data=s.acceptDatagram(f,now)||result.Data}
		}
	}
	return result,nil
}

// Stream implements a reliable ordered byte stream with independent
// receive credit. ACK means buffered acceptance, not destination write.
type Stream struct {
	mux *Mux
 ctx context.Context
 cancel context.CancelFunc
	id uint32
	changed chan struct{}
	err error
	appClosed,retired bool
	readDeadline,writeDeadline time.Time
	tx,rx []byte
	txBase,txEnd,txNext,peerConsumed uint64
	flights []flight
	txFin,txFinAck bool
	finDue,creditDue time.Time
	rxContig,rxConsumed,rxFinal,lastCredit uint64
	rxFin,ackDirty bool
	rxRanges []interval
	resetAt,resetDue,graceAt time.Time
	dgEnabled bool
	dgNext,dgHighest uint64
	dgSeen [128]uint64
	dgTx []outDatagram
	dgRx [][]byte
	dgParts map[uint64]*assembly
	dgTxBytes,dgRxBytes,dgPartBytes int
}

func(s *Stream)signal(){close(s.changed);s.changed=make(chan struct{});s.mux.notify()}
func(s *Stream)ID()uint32{return s.id}
func(s *Stream)Context()context.Context{return s.ctx}
func(s *Stream)abortLocked(err error){
	if s.retired||s.err!=nil{return}
	s.err=err;s.cancel();s.mux.account.localResets.Add(1);s.resetAt=time.Now();s.resetDue=time.Time{};s.signal()
}
func(s *Stream)Abort(){s.mux.mu.Lock();defer s.mux.mu.Unlock();s.abortLocked(net.ErrClosed)}
func waitFor(ctx context.Context,wake <-chan struct{},deadline time.Time)error{
 return waitForEither(ctx,wake,nil,deadline)
}
func waitForEither(ctx context.Context,wake,shared <-chan struct{},deadline time.Time)error{
 if deadline.IsZero(){
  select{case <-wake:return nil;case <-shared:return nil;case <-ctx.Done():return net.ErrClosed}
 }
 d:=time.Until(deadline);if d<=0{return os.ErrDeadlineExceeded}
 timer:=time.NewTimer(d);defer timer.Stop()
 select{case <-wake:return nil;case <-shared:return nil;case <-timer.C:return os.ErrDeadlineExceeded;case <-ctx.Done():return net.ErrClosed}
}
func ringPut(buf []byte,offset uint64,data []byte){
	i:=int(offset%uint64(len(buf)));n:=copy(buf[i:],data);copy(buf,data[n:])
}
func ringGet(buf []byte,offset uint64,out []byte){
	i:=int(offset%uint64(len(buf)));n:=copy(out,buf[i:]);copy(out[n:],buf)
}

func(s *Stream)Read(p []byte)(int,error){
	if len(p)==0{return 0,nil}
	for{
		m:=s.mux;m.mu.Lock()
		if s.err!=nil{e:=s.err;m.mu.Unlock();return 0,e}
		if s.appClosed||s.retired||m.closed{m.mu.Unlock();return 0,net.ErrClosed}
		if !s.readDeadline.IsZero()&&!time.Now().Before(s.readDeadline){m.mu.Unlock();return 0,os.ErrDeadlineExceeded}
		if s.rxConsumed<s.rxContig{
			n:=int(min(uint64(len(p)),s.rxContig-s.rxConsumed))
			ringGet(s.rx,s.rxConsumed,p[:n]);s.rxConsumed+=uint64(n)
			if s.rxConsumed-s.lastCredit>=window/4||(s.rxFin&&s.rxConsumed==s.rxFinal){
				s.ackDirty=true;s.signal()
			}
			m.mu.Unlock();return n,nil
		}
		if s.rxFin&&s.rxConsumed==s.rxFinal{m.mu.Unlock();return 0,io.EOF}
		ch,d:=s.changed,s.readDeadline;m.mu.Unlock()
		if e:=waitFor(m.ctx,ch,d);e!=nil{return 0,e}
	}
}
func(s *Stream)Write(p []byte)(int,error){
	written:=0
	for written<len(p){
		m:=s.mux;m.mu.Lock()
		if s.err!=nil{e:=s.err;m.mu.Unlock();return written,e}
		if s.txFin||s.appClosed||s.retired||m.closed{m.mu.Unlock();return written,net.ErrClosed}
		if !s.writeDeadline.IsZero()&&!time.Now().Before(s.writeDeadline){m.mu.Unlock();return written,os.ErrDeadlineExceeded}
		free:=m.sendFree(s)
		if free>0{
			n:=min(free,len(p)-written)
			if uint64(n)>maxOffset-s.txEnd{s.abortLocked(ErrProtocol);m.mu.Unlock();return written,ErrProtocol}
			ringPut(s.tx,s.txEnd,p[written:written+n]);s.txEnd+=uint64(n);m.account.submitted.Add(uint64(n));written+=n;s.signal();m.mu.Unlock();continue
		}
  ch,d:=s.changed,s.writeDeadline
  var shared <-chan struct{}
  if m.sendBudget>0{
   shared=m.sendChanged
   if s.txEnd-s.txBase<window{m.sendBudgetWaits++}
  }
  m.mu.Unlock()
  if e:=waitForEither(m.ctx,ch,shared,d);e!=nil{return written,e}
	}
	return written,nil
}
func(s *Stream)CloseWrite()error{
	m:=s.mux;m.mu.Lock();defer m.mu.Unlock()
	if s.err!=nil{return s.err}
	if s.appClosed||s.retired||m.closed{return net.ErrClosed}
	s.txFin=true;s.signal();return nil
}
func(s *Stream)Close()error{
	m:=s.mux;m.mu.Lock();defer m.mu.Unlock()
	if s.appClosed||s.retired{return nil}
	s.appClosed=true
	if !s.dgEnabled&&s.txFin&&s.rxFin&&s.rxConsumed==s.rxFinal{
		s.signal();return nil
	}
	s.abortLocked(net.ErrClosed);s.signal();return nil
}
type streamAddr string
func(a streamAddr)Network()string{return "multidns-v2"}
func(a streamAddr)String()string{return string(a)}
func(s *Stream)LocalAddr()net.Addr{return streamAddr("local")}
func(s *Stream)RemoteAddr()net.Addr{return streamAddr("remote")}
func(s *Stream)SetDeadline(t time.Time)error{
	s.mux.mu.Lock();defer s.mux.mu.Unlock();s.readDeadline=t;s.writeDeadline=t;s.signal();return nil
}
func(s *Stream)SetReadDeadline(t time.Time)error{
	s.mux.mu.Lock();defer s.mux.mu.Unlock();s.readDeadline=t;s.signal();return nil
}
func(s *Stream)SetWriteDeadline(t time.Time)error{
	s.mux.mu.Lock();defer s.mux.mu.Unlock();s.writeDeadline=t;s.signal();return nil
}
var _ net.Conn=(*Stream)(nil)

// QueueSnapshot is a read-only diagnostic, not an admission signal.
// Buffered acceptance and peer consumption are not proof of final sink delivery.
type QueueSnapshot struct {
 PendingBytes uint64 `json:"pending_send_bytes"`
 UnsentBytes uint64 `json:"unsent_bytes"`
 OutstandingBytes uint64 `json:"outstanding_range_bytes"`
 ReadableBytes uint64 `json:"readable_bytes"`
 OutOfOrderBytes uint64 `json:"out_of_order_bytes"`
 CreditBlockedStreams int `json:"credit_blocked_streams"`
 AwaitingAckStreams int `json:"awaiting_ack_streams"`
 ExpiredRanges int `json:"expired_ranges"`
 AbortingStreams int `json:"aborting_streams"`
 DatagramPendingBytes uint64 `json:"datagram_pending_bytes"`
 SendReadyStreams int `json:"send_ready_streams"`
 FlightSpanBlockedStreams int `json:"flight_span_blocked_streams"`
 ReadyControlFrames int `json:"ready_control_frames"`
 SendBudgetBytes int `json:"send_budget_bytes"`
 SendReserveBytes int `json:"send_reserve_bytes_per_stream"`
 SharedPendingBytes int `json:"shared_send_pending_bytes"`
 SendBudgetWaits uint64 `json:"send_budget_waits"`
}
func(m *Mux)QueueSnapshot(now time.Time)QueueSnapshot{
 m.mu.Lock();defer m.mu.Unlock()
 q:=QueueSnapshot{ReadyControlFrames:len(m.pending),SendBudgetBytes:m.sendBudget,SendReserveBytes:m.sendReserve,SendBudgetWaits:m.sendBudgetWaits}
 if m.sendBudget>0{q.SharedPendingBytes=m.sharedSendUsed()}
 for _,s:=range m.streams{
  if s.retired{continue}
  if s.err!=nil{q.AbortingStreams++}
  if s.dataReady(now){q.SendReadyStreams++}
  if _,ok:=s.nextControl(now);ok{q.ReadyControlFrames++}
  if s.err==nil&&s.txNext<min(s.txEnd,s.peerConsumed+window)&&len(s.flights)>=maxFlightSpans{q.FlightSpanBlockedStreams++}
  q.DatagramPendingBytes+=uint64(s.dgTxBytes)
  q.PendingBytes+=s.txEnd-s.txBase
  q.UnsentBytes+=s.txEnd-s.txNext
  q.ReadableBytes+=s.rxContig-s.rxConsumed
  if s.txEnd>s.txNext&&s.txNext>=s.peerConsumed+window{q.CreditBlockedStreams++}
  if len(s.flights)>0{q.AwaitingAckStreams++}
  for _,r:=range s.flights{
   q.OutstandingBytes+=r.end-r.start
   if !now.Before(r.due){q.ExpiredRanges++}
  }
  for _,r:=range s.rxRanges{q.OutOfOrderBytes+=r.end-r.start}
 }
 return q
}

// Sweep reclaims completed/reset streams and expires queued datagrams even
// when the peer has stopped sending traffic. It performs no network I/O.
func(m *Mux)Sweep(now time.Time){
 m.mu.Lock()
 defer m.mu.Unlock()
 if !m.closed{m.cleanup(now)}
}
