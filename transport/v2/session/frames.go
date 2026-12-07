package session

import (
	"encoding/binary"
	"errors"
)

const (
	dataFrame byte = iota + 1
	ackFrame
	finFrame
	resetFrame
	resetAckFrame
	creditFrame
	datagramFrame
	moreFrame
	lastFrame = 0x80
	maxID = 65535
	maxOffset = uint64(1)<<48
	maxDatagram = 65507
	maxAckRanges = 8
	maxFrames = 64
)

var ErrFrame = errors.New("invalid v2 logical frame")

type interval struct { start, end uint64 }
type frame struct {
	kind byte
	id uint32
	offset, consumed, sequence, total uint64
	fin bool
	ranges []interval
	data []byte
}

func uv(b []byte, n uint64) []byte { return binary.AppendUvarint(b,n) }
func uvSize(n uint64) int {
	k:=1
	for n>=128 { n>>=7; k++ }
	return k
}

// Only the final DATA/DATAGRAM frame may omit its length. All other
// fields are present solely for the particular logical operation.
func encodeFrame(b []byte, f frame, last bool) []byte {
	kind:=f.kind
	if last && (kind==dataFrame || kind==datagramFrame) {kind|=lastFrame}
	b=append(b,kind)
	if f.kind==moreFrame{return b}
	b=uv(b,uint64(f.id))
	switch f.kind {
	case dataFrame:
		b=uv(b,f.offset)
		if !last {b=uv(b,uint64(len(f.data)))}
		b=append(b,f.data...)
	case ackFrame:
		b=uv(b,f.offset); b=uv(b,f.consumed)
		flags:=byte(len(f.ranges)); if f.fin {flags|=0x80}
		b=append(b,flags)
		for _,r:=range f.ranges {b=uv(b,r.start-f.offset);b=uv(b,r.end-r.start)}
	case finFrame:
		b=uv(b,f.offset)
	case datagramFrame:
		b=uv(b,f.sequence); b=uv(b,f.offset); b=uv(b,f.total)
		if !last {b=uv(b,uint64(len(f.data)))}
		b=append(b,f.data...)
	}
	return b
}

// Decoder validates the complete packet before it is handed to the state
// machine. Canonical integers, bounded lengths and range ordering are required.
func decodeFrames(b []byte)([]frame,error){
	if len(b)>4096{return nil,ErrFrame}
	out:=make([]frame,0,4)
	take:=func()(uint64,bool){
		v,n:=binary.Uvarint(b)
		if n<=0||n!=uvSize(v){return 0,false}
		b=b[n:];return v,true
	}
	for len(b)>0 {
		if len(out)>=maxFrames{return nil,ErrFrame}
		k:=b[0];b=b[1:]
		last:=k&lastFrame!=0;k&^=lastFrame
		f:=frame{kind:k}
		if k==moreFrame {
			if last{return nil,ErrFrame}
			out=append(out,f);continue
		}
		if last&&k!=dataFrame&&k!=datagramFrame{return nil,ErrFrame}
		id,ok:=take()
		if !ok||id==0||id>maxID{return nil,ErrFrame}
		f.id=uint32(id)
		switch k {
		case dataFrame,datagramFrame:
			if k==datagramFrame{
				f.sequence,ok=take();if !ok||f.sequence==0||f.sequence>maxOffset{return nil,ErrFrame}
			}
			f.offset,ok=take();if !ok||f.offset>maxOffset{return nil,ErrFrame}
			if k==datagramFrame {
				f.total,ok=take();if !ok||f.total>maxDatagram{return nil,ErrFrame}
			}
			n:=uint64(len(b))
			if !last{n,ok=take();if !ok||n>uint64(len(b)){return nil,ErrFrame}}
			if n>4096||f.offset+n>maxOffset{return nil,ErrFrame}
			if k==dataFrame&&n==0{return nil,ErrFrame}
			if k==datagramFrame&&(f.offset+n>f.total||(n==0&&f.total!=0)){return nil,ErrFrame}
			f.data=b[:int(n)];b=b[int(n):]
		case ackFrame:
			f.offset,ok=take();if !ok||f.offset>maxOffset{return nil,ErrFrame}
			f.consumed,ok=take();if !ok||f.consumed>f.offset||len(b)==0{return nil,ErrFrame}
			flags:=b[0];b=b[1:]
			count:=int(flags&0x7f);f.fin=flags&0x80!=0
			if count>maxAckRanges{return nil,ErrFrame}
			previous:=f.offset
			for i:=0;i<count;i++ {
				delta,ok:=take();if !ok||delta>maxOffset-f.offset{return nil,ErrFrame}
				start:=f.offset+delta
				n,ok:=take();if !ok||n==0||start<=previous||n>maxOffset-start{return nil,ErrFrame}
				end:=start+n
				f.ranges=append(f.ranges,interval{start,end});previous=end
			}
		case finFrame:
			f.offset,ok=take();if !ok||f.offset>maxOffset{return nil,ErrFrame}
		case resetFrame,resetAckFrame,creditFrame:
		default:return nil,ErrFrame
		}
		out=append(out,f)
	}
	return out,nil
}
