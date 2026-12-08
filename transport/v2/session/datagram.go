package session

import (
	"net"
	"os"
	"time"
)

const (
	datagramLifetime = 3*time.Second
	maxDatagramQueue = 64
	maxAssemblies = 8
)

type outDatagram struct {
	seq uint64
	data []byte
	offset int
	at time.Time
}
type assembly struct {
	data []byte
	ranges []interval
	at time.Time
}

// DatagramConn preserves UDP message boundaries. Fragments are not retransmitted;
// incomplete or expired datagrams are discarded independently of reliable streams.
type DatagramConn struct{*Stream}
func(s *Stream)Datagrams()*DatagramConn{
	s.mux.mu.Lock();defer s.mux.mu.Unlock()
	s.dgEnabled=true
	if s.dgParts==nil{s.dgParts=map[uint64]*assembly{}}
	return &DatagramConn{s}
}
func(d *DatagramConn)Read(p []byte)(int,error){
	s:=d.Stream
	for{
		m:=s.mux;m.mu.Lock()
		if s.err!=nil{e:=s.err;m.mu.Unlock();return 0,e}
		if s.appClosed||s.retired||m.closed{m.mu.Unlock();return 0,net.ErrClosed}
		if !s.readDeadline.IsZero()&&!time.Now().Before(s.readDeadline){m.mu.Unlock();return 0,os.ErrDeadlineExceeded}
		if len(s.dgRx)>0{
			b:=s.dgRx[0];s.dgRx[0]=nil;s.dgRx=s.dgRx[1:]
			s.dgRxBytes-=len(b);n:=copy(p,b);m.mu.Unlock();return n,nil
		}
		ch,deadline:=s.changed,s.readDeadline;m.mu.Unlock()
		if e:=waitFor(m.ctx,ch,deadline);e!=nil{return 0,e}
	}
}
func(d *DatagramConn)Write(p []byte)(int,error){
	if len(p)>maxDatagram{return 0,ErrFrame}
	s:=d.Stream
	for{
		m:=s.mux;m.mu.Lock()
		if s.err!=nil{e:=s.err;m.mu.Unlock();return 0,e}
		if s.appClosed||s.retired||m.closed{m.mu.Unlock();return 0,net.ErrClosed}
		if !s.writeDeadline.IsZero()&&!time.Now().Before(s.writeDeadline){m.mu.Unlock();return 0,os.ErrDeadlineExceeded}
		now:=time.Now();s.expireDatagrams(now)
		if len(s.dgTx)<maxDatagramQueue&&s.dgTxBytes+len(p)<=window{
			if s.dgNext>=maxOffset{m.mu.Unlock();return 0,ErrFrame}
			s.dgNext++
			s.dgTx=append(s.dgTx,outDatagram{seq:s.dgNext,data:append([]byte(nil),p...),at:now})
			s.dgTxBytes+=len(p);m.account.datagramSubmitted.Add(uint64(len(p)));s.signal();m.mu.Unlock();return len(p),nil
		}
		ch,deadline:=s.changed,s.writeDeadline;m.mu.Unlock()
		if e:=waitFor(m.ctx,ch,deadline);e!=nil{return 0,e}
	}
}
func(s *Stream)finishPart(seq uint64){
	if a:=s.dgParts[seq];a!=nil{s.dgPartBytes-=len(a.data);delete(s.dgParts,seq)}
	s.dgSeen[seq%uint64(len(s.dgSeen))]=seq
}
func(s *Stream)expireDatagrams(now time.Time){
	for seq,a:=range s.dgParts{
		if now.Sub(a.at)>datagramLifetime || (seq<=s.dgHighest&&s.dgHighest-seq>=uint64(len(s.dgSeen))){
			s.finishPart(seq)
		}
	}
	for len(s.dgTx)>0&&now.Sub(s.dgTx[0].at)>datagramLifetime{
		s.mux.account.datagramExpired.Add(uint64(len(s.dgTx[0].data)));s.dgTxBytes-=len(s.dgTx[0].data);s.dgTx[0]=outDatagram{};s.dgTx=s.dgTx[1:];s.signal()
	}
}
func(s *Stream)acceptDatagram(f frame,now time.Time)bool{
	if f.sequence<=s.dgHighest&&s.dgHighest-f.sequence>=uint64(len(s.dgSeen)){return false}
	if f.sequence>s.dgHighest{s.dgHighest=f.sequence}
	s.expireDatagrams(now)
	if s.dgSeen[f.sequence%uint64(len(s.dgSeen))]==f.sequence{return false}
	a:=s.dgParts[f.sequence]
	if a==nil{
		if len(s.dgParts)>=maxAssemblies||s.dgPartBytes+int(f.total)>window{
			s.finishPart(f.sequence);return false
		}
		a=&assembly{data:make([]byte,int(f.total)),at:now}
		s.dgParts[f.sequence]=a;s.dgPartBytes+=int(f.total)
	}
	if uint64(len(a.data))!=f.total{s.finishPart(f.sequence);return false}
	r:=interval{f.offset,f.offset+uint64(len(f.data))}
	for _,v:=range a.ranges{
		for p:=max(v.start,r.start);p<min(v.end,r.end);p++{
			if a.data[p]!=f.data[p-r.start]{s.finishPart(f.sequence);return false}
		}
	}
	if r.end>r.start{
		a.ranges=mergeRange(a.ranges,r)
		if len(a.ranges)>maxReceiveSpans{s.finishPart(f.sequence);return false}
		copy(a.data[r.start:r.end],f.data)
	}
	if f.total==0||(len(a.ranges)==1&&a.ranges[0]==(interval{0,f.total})){
		if len(s.dgRx)<maxDatagramQueue&&s.dgRxBytes+len(a.data)<=window{
			s.dgRx=append(s.dgRx,a.data);s.dgRxBytes+=len(a.data);s.signal()
		}
		s.finishPart(f.sequence)
	}
	return true
}
func(s *Stream)buildDatagram(room int,now time.Time)([]byte,bool){
	s.expireDatagrams(now)
	if len(s.dgTx)==0{return nil,false}
	d:=&s.dgTx[0]
	f:=frame{kind:datagramFrame,id:s.id,sequence:d.seq,offset:uint64(d.offset),total:uint64(len(d.data))}
	header:=len(encodeFrame(nil,f,true))
	if room<header||(room==header&&d.offset<len(d.data)){return nil,false}
	n:=min(room-header,len(d.data)-d.offset)
	last:=header+uvSize(uint64(n))+n>room
	if !last&&room-(header+uvSize(uint64(n))+n)<4{last=true}
	f.data=d.data[d.offset:d.offset+n]
	b:=encodeFrame(nil,f,last)
	if len(b)>room{return nil,false}
	d.offset+=n
	if d.offset==len(d.data){
		s.mux.account.datagramFramed.Add(uint64(len(d.data)));s.dgTxBytes-=len(d.data);s.dgTx[0]=outDatagram{};s.dgTx=s.dgTx[1:];s.signal()
	}
	return b,last
}
var _ net.Conn=(*DatagramConn)(nil)
