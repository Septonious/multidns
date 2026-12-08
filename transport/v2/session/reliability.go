package session

import "time"

// mergeRange returns sorted, nonoverlapping, nonadjacent ranges.
func mergeRange(rs []interval,r interval)[]interval{
	out:=make([]interval,0,len(rs)+1)
	inserted:=false
	for _,v:=range rs{
		if v.end<r.start{out=append(out,v);continue}
		if r.end<v.start{
			if !inserted{out=append(out,r);inserted=true}
			out=append(out,v);continue
		}
		r.start=min(r.start,v.start);r.end=max(r.end,v.end)
	}
	if !inserted{out=append(out,r)}
	return out
}

func(s *Stream)acceptData(off uint64,data []byte)(bool,error){
	end:=off+uint64(len(data))
	if end>s.rxConsumed+window||(s.rxFin&&end>s.rxFinal){return false,ErrProtocol}
	s.ackDirty=true
	if end<=s.rxContig{s.signal();return false,nil}
	start:=max(off,s.rxContig)
	r:=interval{start,end}
	// Detect conflicting data for still-buffered out-of-order bytes.
	for _,v:=range s.rxRanges{
		a,b:=max(v.start,r.start),min(v.end,r.end)
		for p:=a;p<b;p++{if s.rx[p%window]!=data[p-off]{return false,ErrProtocol}}
		if v.start<=r.start&&v.end>=r.end{s.signal();return false,nil}
	}
	rs:=mergeRange(s.rxRanges,r)
	if len(rs)>maxReceiveSpans{s.signal();return false,nil}
	ringPut(s.rx,start,data[start-off:])
	s.rxRanges=rs
	if len(rs)>0&&rs[0].start<=s.rxContig{
		s.rxContig=rs[0].end;s.rxRanges=rs[1:]
	}
	s.signal();return true,nil
}

func subtract(rs []flight,cut interval)[]flight{
	out:=make([]flight,0,len(rs)+1)
	for _,v:=range rs{
		if cut.end<=v.start||cut.start>=v.end{out=append(out,v);continue}
		if v.start<cut.start{out=append(out,flight{interval{v.start,cut.start},v.due})}
		if cut.end<v.end{out=append(out,flight{interval{cut.end,v.end},v.due})}
	}
	return out
}
func(s *Stream)acceptAck(f frame)error{
	if f.offset>s.txNext||f.consumed>f.offset||
		(f.fin&&(!s.txFin||f.offset!=s.txEnd||s.txNext!=s.txEnd)){return ErrProtocol}
	for _,r:=range f.ranges{if r.end>s.txNext{return ErrProtocol}}
	if f.offset>s.txBase{
		s.txBase=f.offset
		s.flights=subtract(s.flights,interval{0,f.offset})
  s.mux.signalSendBudget()
	}
	for _,r:=range f.ranges{s.flights=subtract(s.flights,r)}
	s.peerConsumed=max(s.peerConsumed,f.consumed)
	if f.fin{s.txFinAck=true}
	s.signal();return nil
}
func(s *Stream)rangeReady(now time.Time)(interval,int,bool){
	for i,v:=range s.flights{
		if !now.Before(v.due){return v.interval,i,true}
	}
	end:=min(s.txEnd,s.peerConsumed+window)
	if s.txNext<end&&len(s.flights)<maxFlightSpans{return interval{s.txNext,end},-1,true}
	return interval{},0,false
}
func(s *Stream)markSent(r interval,index int,due time.Time){
	if index<0{
		s.txNext=r.end;s.flights=append(s.flights,flight{r,due});return
	}
	old:=s.flights[index]
	s.flights[index]=flight{r,due}
	if r.end<old.end{
		s.flights=append(s.flights,flight{})
		copy(s.flights[index+2:],s.flights[index+1:])
		s.flights[index+1]=flight{interval{r.end,old.end},old.due}
	}
}
func(s *Stream)nextControl(now time.Time)(frame,bool){
	if s.err!=nil {
		return frame{kind:resetFrame,id:s.id},!now.Before(s.resetDue)
	}
	if s.ackDirty{
		return frame{kind:ackFrame,id:s.id,offset:s.rxContig,consumed:s.rxConsumed,
			fin:s.rxFin&&s.rxContig==s.rxFinal,ranges:s.rxRanges[:min(len(s.rxRanges),maxAckRanges)]},true
	}
	if s.txFin&&!s.txFinAck&&s.txNext==s.txEnd&&!now.Before(s.finDue){
		return frame{kind:finFrame,id:s.id,offset:s.txEnd},true
	}
	if s.txNext<s.txEnd&&s.txNext>=s.peerConsumed+window&&!now.Before(s.creditDue){
		return frame{kind:creditFrame,id:s.id},true
	}
	return frame{},false
}
func(s *Stream)controlSent(f frame,now time.Time,rto time.Duration){
	switch f.kind{
	case ackFrame:s.ackDirty=false;s.lastCredit=f.consumed
	case finFrame:s.finDue=now.Add(rto)
	case resetFrame:s.resetDue=now.Add(rto)
	case creditFrame:s.creditDue=now.Add(max(rto,250*time.Millisecond))
	}
}
func(s *Stream)dataReady(now time.Time)bool{
	if s.err!=nil{return false}
	_,_,ok:=s.rangeReady(now);return ok||len(s.dgTx)>0
}
func(m *Mux)hasSend(now time.Time)bool{
	if len(m.pending)>0{return true}
	for _,s:=range m.streams{
		if _,ok:=s.nextControl(now);ok||s.dataReady(now){return true}
	}
	return false
}
// NeedsPacketRecovery conservatively checks whether a previously sent
// packet still has reliable work. Selectively acknowledged DATA no longer
// occupies the flight ranges. Control frames are retained because a lost
// control message cannot be inferred delivered from local state alone.
func(m *Mux)NeedsPacketRecovery(payload []byte)bool{
 fs,e:=decodeFrames(payload);if e!=nil{return true}
 m.mu.Lock();defer m.mu.Unlock()
 for _,f:=range fs{
  switch f.kind{
  case dataFrame:
   s:=m.streams[f.id];if s==nil||s.err!=nil{continue}
   end:=f.offset+uint64(len(f.data))
   for _,v:=range s.flights{if v.start<end&&v.end>f.offset{return true}}
  case moreFrame:
   // A demand hint is not reliable work.
  case datagramFrame:
   // Preserve the existing exact-packet recovery policy for datagrams.
   return true
  default:return true
  }
 }
 return false
}

// A stream with a longer header must not strand a shorter frame behind it.
// The check is read-only and mirrors the builder's minimum encoded size.
func(s *Stream)fitsData(room int,now time.Time)bool{
 if s.err!=nil{return false}
 if r,_,ok:=s.rangeReady(now);ok{
  return room>1+uvSize(uint64(s.id))+uvSize(r.start)
 }
 if len(s.dgTx)==0{return false}
 d:=s.dgTx[0]
 header:=1+uvSize(uint64(s.id))+uvSize(d.seq)+uvSize(uint64(d.offset))+uvSize(uint64(len(d.data)))
 return room>=header&& (d.offset==len(d.data)||room>header)
}
func(m *Mux)HasSend(now time.Time)bool{
	m.mu.Lock();defer m.mu.Unlock()
	m.cleanup(now);return !m.closed&&m.hasSend(now)
}

// Build makes a session-wide batch. Control receives a bounded reservation;
// data is round-robin with a limited short-work preference. No stream owns
// a physical DNS request or an independent polling worker.
func(m *Mux)Build(maxBytes int,now time.Time,rto time.Duration,hint bool)[]byte{
	if maxBytes<=0{return nil}
	maxBytes=min(maxBytes,4096);rto=max(100*time.Millisecond,min(rto,5*time.Second))
	m.mu.Lock();defer m.mu.Unlock()
	if m.closed{return nil}
	m.cleanup(now)
	out:=make([]byte,0,maxBytes)
	limit:=maxBytes
	if hint&&limit>1{out=append(out,moreFrame)}
	data:=false
	for _,s:=range m.streams{if s.dataReady(now){data=true;break}}
	controlLimit:=limit
	if data{controlLimit=max(len(out),limit/2)}
	frames:=0
	for len(m.pending)>0&&frames<maxFrames-1{
		f:=m.pending[0];b:=encodeFrame(nil,f,false)
		if len(out)+len(b)>controlLimit{break}
		out=append(out,b...);m.pending=m.pending[1:];frames++
	}
	n:=len(m.order)
	if n>0{
		start:=m.controlCursor%n
		for i:=0;i<n&&frames<maxFrames-1;i++{
			index:=(start+i)%n;s:=m.streams[m.order[index]]
			f,ok:=s.nextControl(now);if !ok{continue}
			b:=encodeFrame(nil,f,false)
			for len(out)+len(b)>controlLimit&&len(f.ranges)>0{
				f.ranges=f.ranges[:len(f.ranges)-1];b=encodeFrame(nil,f,false)
			}
			if len(out)+len(b)>controlLimit{continue}
			out=append(out,b...);s.controlSent(f,now,rto);frames++;m.controlCursor=(index+1)%n
		}
	}
	for n>0&&frames<maxFrames-1&&len(out)+3<limit{
		chosen:=-1
		start:=m.cursor%n
		// At most three short-work choices before a normal RR choice.
		if m.smallRun<3{
			for i:=0;i<n;i++{
				index:=(start+i)%n;s:=m.streams[m.order[index]]
				if s.fitsData(limit-len(out),now)&&(s.txEnd-s.txBase<=2048||s.txBase<2048){
					chosen=index;m.smallRun++;break
				}
			}
		}
		if chosen<0{
			for i:=0;i<n;i++{
				index:=(start+i)%n
				if m.streams[m.order[index]].fitsData(limit-len(out),now){chosen=index;break}
			}
			m.smallRun=0
		}
		if chosen<0{break}
		s:=m.streams[m.order[chosen]]
		b,last:=s.buildData(limit-len(out),now,rto)
		if len(b)==0{break}
		out=append(out,b...);frames++;m.cursor=(chosen+1)%n
		if last{break}
	}
	if hint&&len(out)>0&&out[0]==moreFrame&&!m.hasSend(now){out=out[1:]}
	return out
}
func(s *Stream)buildData(room int,now time.Time,rto time.Duration)([]byte,bool){
	r,index,ok:=s.rangeReady(now)
	if !ok{return s.buildDatagram(room,now)}
	f:=frame{kind:dataFrame,id:s.id,offset:r.start}
	header:=len(encodeFrame(nil,f,true))
	if room<=header{return nil,false}
	n:=int(min(r.end-r.start,uint64(room-header)))
	last:=header+uvSize(uint64(n))+n>room
	if !last&&room-(header+uvSize(uint64(n))+n)<4 {last=true}
	f.data=make([]byte,n);ringGet(s.tx,r.start,f.data)
	b:=encodeFrame(nil,f,last)
	if len(b)>room{return nil,false}
	s.markSent(interval{r.start,r.start+uint64(n)},index,now.Add(rto))
	return b,last
}

// PacketFailed only accelerates still-unacknowledged reliable ranges. A
// successful member of a resolver race never calls this method.
func(m *Mux)PacketFailed(payload []byte,now time.Time){
 fs,e:=decodeFrames(payload);if e!=nil{return}
 m.mu.Lock();defer m.mu.Unlock()
 for _,f:=range fs{
  s:=m.streams[f.id];if s==nil{continue}
  switch f.kind{
  case dataFrame:
   end:=f.offset+uint64(len(f.data))
   for i:=range s.flights{
    r:=&s.flights[i]
    if r.start<end&&r.end>f.offset{r.due=now.Add(50*time.Millisecond)}
   }
  case ackFrame:s.ackDirty=true
  case finFrame:if !s.txFinAck{s.finDue=now}
  case resetFrame:if s.err!=nil{s.resetDue=now}
  case creditFrame:s.creditDue=now
  }
 }
 m.notify()
}
