package session

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func testMuxPair(t *testing.T)(*Mux,*Mux,<-chan *Stream){
	t.Helper()
	opened:=make(chan *Stream,8)
	a:=NewMux(context.Background(),false,nil,nil,nil)
	b:=NewMux(context.Background(),true,nil,nil,func(s *Stream){opened<-s})
	t.Cleanup(a.Close);t.Cleanup(b.Close)
	return a,b,opened
}
func transfer(t *testing.T,a,b *Mux,budget int,now time.Time)[]byte{
	t.Helper()
	p:=a.Build(budget,now,200*time.Millisecond,false)
	if _,e:=b.Apply(p,now);e!=nil{t.Fatal(e)}
	return p
}
func TestIndependentStreamsReorderAndSelectiveRecovery(t *testing.T){
	a,b,opened:=testMuxPair(t)
	now:=time.Now()
	x,_:=a.Open();y,_:=a.Open()
	x.Write(bytes.Repeat([]byte{9},300))
	y.Write([]byte("interactive"))
	first:=a.Build(60,now,200*time.Millisecond,false)
	// First packet is lost. Subsequent packets and ACKs must not be blocked.
	for i:=0;i<20;i++{transfer(t,a,b,60,now);transfer(t,b,a,60,now)}
	var xx,yy *Stream
	for i:=0;i<2;i++{
		select{case s:=<-opened:if s.ID()==x.ID(){xx=s}else{yy=s}
		case <-time.After(time.Second):t.Fatal("missing stream")}
	}
	if xx==nil||yy==nil{t.Fatal("missing stream identity")}
	// Independent interactive stream delivers while the first stream has a gap.
	yy.SetReadDeadline(time.Now().Add(time.Second))
	out:=make([]byte,11);if _,e:=io.ReadFull(yy,out);e!=nil||string(out)!="interactive"{t.Fatal(string(out),e)}
	// Recover the dropped prefix; reordered duplicate packets are idempotent.
	for i:=0;i<20;i++{transfer(t,a,b,43,now.Add(time.Second));transfer(t,b,a,60,now.Add(time.Second))}
	if _,e:=b.Apply(first,now.Add(time.Second));e!=nil{t.Fatal(e)}
	x.CloseWrite()
	for i:=0;i<10;i++{transfer(t,a,b,60,now.Add(2*time.Second));transfer(t,b,a,60,now.Add(2*time.Second))}
	xx.SetReadDeadline(time.Now().Add(time.Second))
	got,e:=io.ReadAll(xx);if e!=nil||!bytes.Equal(got,bytes.Repeat([]byte{9},300)){t.Fatal(len(got),e)}
}
func TestFlowCreditAndDeadline(t *testing.T){
	a,b,opened:=testMuxPair(t)
	x,_:=a.Open()
	x.SetWriteDeadline(time.Now().Add(20*time.Millisecond))
	if n,e:=x.Write(make([]byte,window+1));n!=window||!errors.Is(e,os.ErrDeadlineExceeded){t.Fatal(n,e)}
	now:=time.Now()
	for i:=0;i<150;i++{transfer(t,a,b,1000,now);transfer(t,b,a,1000,now)}
	var y *Stream
	select{case y=<-opened:case <-time.After(time.Second):t.Fatal("no stream")}
	y.SetReadDeadline(time.Now().Add(time.Second))
	data:=make([]byte,window)
	if _,e:=io.ReadFull(y,data);e!=nil{t.Fatal(e)}
	transfer(t,b,a,1000,now)
	x.SetWriteDeadline(time.Now().Add(time.Second))
	if _,e:=x.Write([]byte{7});e!=nil{t.Fatal(e)}
	transfer(t,a,b,1000,now);transfer(t,b,a,1000,now)
	if _,e:=io.ReadFull(y,data[:1]);e!=nil||data[0]!=7{t.Fatal(e)}
}
func TestDatagramFragmentReorderingAndLoss(t *testing.T){
	a,b,opened:=testMuxPair(t)
	x,_:=a.Open();x.Write([]byte{1})
	now:=time.Now();transfer(t,a,b,100,now)
	var y *Stream
	select{case y=<-opened:case <-time.After(time.Second):t.Fatal("no stream")}
	transfer(t,b,a,100,now)
	dx,dy:=x.Datagrams(),y.Datagrams()
	payload:=bytes.Repeat([]byte("message"),100)
	dx.Write(payload)
	var packets [][]byte
	for a.HasSend(now){p:=a.Build(100,now,200*time.Millisecond,false);if len(p)==0{t.Fatal("no progress")};packets=append(packets,p)}
	for i:=len(packets)-1;i>=0;i--{if _,e:=b.Apply(packets[i],now);e!=nil{t.Fatal(e)}}
	_,_=b.Apply(packets[0],now)
	dy.SetReadDeadline(time.Now().Add(time.Second))
	buf:=make([]byte,1000);n,e:=dy.Read(buf);if e!=nil||!bytes.Equal(buf[:n],payload){t.Fatal(n,e)}
	dx.Write(payload);_ = a.Build(100,now,200*time.Millisecond,false)
	for a.HasSend(now){transfer(t,a,b,100,now)}
	dy.SetReadDeadline(time.Now().Add(20*time.Millisecond))
	if _,e:=dy.Read(buf);!errors.Is(e,os.ErrDeadlineExceeded){t.Fatal("lost datagram became reliable",e)}
	dx.Write([]byte("next"));for a.HasSend(now){transfer(t,a,b,100,now)}
	dy.SetReadDeadline(time.Now().Add(time.Second))
	n,e=dy.Read(buf);if e!=nil||string(buf[:n])!="next"{t.Fatal(n,e)}
}
