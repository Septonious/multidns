package direct

import (
	"bytes"
	"context"
	"encoding/hex"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"
)

const userA UserID = 12345678
const userB UserID = 23456789

func testKey(n byte) Key { var k Key; for i:=range k { k[i]=n }; return k }

func TestPacketAuthentication(t *testing.T) {
	k:=testKey(7); a:=newAuthenticator(k); now:=time.Unix(1700000000,0)
	p:=make([]byte,HeaderSize+3); copy(p[HeaderSize:],[]byte{1,2,3})
	a.sign(p,clientToServer,sessionID{userA,2},1,now)
	if got:=hex.EncodeToString(p);got!="00bc614e00000000000000026553f10000000001bd28fa5b5bce66e5010203"{t.Fatal("shared packet fixture",got)}
	if seq,e:=a.verify(p,clientToServer,now); e!=nil||seq!=1 { t.Fatal(seq,e) }
	if _,e:=a.verify(p,serverToClient,now);e==nil{t.Fatal("direction accepted")}
	if _,e:=a.verify(p,clientToServer,now.Add(16*time.Second));e==nil{t.Fatal("expired accepted")}
	if _,e:=a.verify(p[:5],clientToServer,now);e==nil{t.Fatal("short accepted")}
	b:=newAuthenticator(testKey(8))
	if _,e:=b.verify(p,clientToServer,now);e==nil{t.Fatal("wrong key accepted")}
	p[HeaderSize]^=1
	if _,e:=a.verify(p,clientToServer,now);e==nil{t.Fatal("tampered accepted")}
	w:=replayWindow{}
	for _,seq:=range []uint32{1,3,2,70,69} {if !w.accept(seq){t.Fatal(seq)}}
	for _,seq:=range []uint32{0,1,69,70}{if w.accept(seq){t.Fatal("replay",seq)}}
	if _,e:=ParseUserID("01234567");e==nil{t.Fatal("noncanonical user")}
	if _,e:=ParseKey("00000000000000000000000000000000");e==nil{t.Fatal("zero credential")}
}

func udpFixture(t *testing.T, limit int)(netip.AddrPort,*Server,func()) {
	t.Helper()
	backend,e:=net.ListenUDP("udp4",&net.UDPAddr{IP:net.IPv4(127,0,0,1)});if e!=nil{t.Fatal(e)}
	doneBackend:=make(chan struct{})
	go func(){defer close(doneBackend); buf:=make([]byte,65536);for {n,addr,e:=backend.ReadFromUDPAddrPort(buf);if e!=nil{return};backend.WriteToUDPAddrPort(buf[:n],addr)}}()
	s,e:=NewServer(Config{Target:backend.LocalAddr().(*net.UDPAddr).AddrPort(),Allowed:[]netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")},Users:map[UserID]Key{userA:testKey(7),userB:testKey(8)},MaxPeers:limit,MaxPayload:1200,IdleTimeout:DefaultIdleTimeout});if e!=nil{backend.Close();t.Fatal(e)}
	l,e:=net.ListenUDP("udp4",&net.UDPAddr{IP:net.IPv4(127,0,0,1)});if e!=nil{backend.Close();t.Fatal(e)}
	ep:=l.LocalAddr().(*net.UDPAddr).AddrPort()
	ctx,cancel:=context.WithCancel(context.Background());done:=make(chan error,1)
	go func(){done<-s.Serve(ctx,l)}()
	var once sync.Once
	stop:=func(){once.Do(func(){cancel();backend.Close();<-doneBackend;select{case e:=<-done:if e!=nil{t.Error(e)};case <-time.After(3*time.Second):t.Error("shutdown timeout")};if s.Snapshot().Active!=0{t.Error("peer leak")}})}
	t.Cleanup(stop)
	return ep,s,stop
}

func waitFor(t *testing.T, predicate func()bool) {
	t.Helper()
	deadline:=time.Now().Add(time.Second)
	for !predicate(){if time.Now().After(deadline){t.Fatal("counter did not converge")};time.Sleep(time.Millisecond)}
}

func TestUDPSessions(t *testing.T) {
	ep,s,_:=udpFixture(t,8)
	var wg sync.WaitGroup
	for i:=0;i<4;i++ { wg.Add(1);go func(i int){defer wg.Done()
		user,key:=userA,testKey(7);if i%2==1{user,key=userB,testKey(8)}
		c,e:=DialUDP(ep,user,key,1200);if e!=nil{t.Error(e);return};defer c.Close()
		buf:=make([]byte,1200)
		for j:=0;j<20;j++ {p:=bytes.Repeat([]byte{byte(i),byte(j)},600);if e:=c.Send(p);e!=nil{t.Error(e);return};c.SetReadDeadline(time.Now().Add(time.Second));n,e:=c.Receive(buf);if e!=nil||!bytes.Equal(p,buf[:n]){t.Error("echo",i,j,e);return}}
		if e:=c.Send(make([]byte,1201));e==nil{t.Error("oversize accepted")}
	}(i)}
	wg.Wait()
	waitFor(t,func()bool{return s.Snapshot().FromService==96000})
	if got:=s.Snapshot();got.Active!=4||got.ToService!=96000{t.Fatal(got)}
}

func TestUDPRejection(t *testing.T) {
	ep,s,_:=udpFixture(t,1)
	raw,e:=net.DialUDP("udp",nil,net.UDPAddrFromAddrPort(ep));if e!=nil{t.Fatal(e)};defer raw.Close()
	other,e:=net.DialUDP("udp",nil,net.UDPAddrFromAddrPort(ep));if e!=nil{t.Fatal(e)};defer other.Close()
	a:=newAuthenticator(testKey(7))
	p:=make([]byte,HeaderSize+3);copy(p[HeaderSize:],[]byte("abc"))
	a.sign(p,clientToServer,sessionID{userA,1},1,time.Now())
	if _,e:=raw.Write(p);e!=nil{t.Fatal(e)}
	raw.SetReadDeadline(time.Now().Add(time.Second))
	buf:=make([]byte,1200+HeaderSize)
	if n,e:=raw.Read(buf);e!=nil||n!=len(p){t.Fatal(n,e)}
	raw.Write(p)
	waitFor(t,func()bool{return s.Snapshot().Replay==1})
	a.sign(p,clientToServer,sessionID{userA,1},2,time.Now())
	other.Write(p)
	waitFor(t,func()bool{return s.Snapshot().Rejected>=1})
	p[HeaderSize]^=1;raw.Write(p)
	waitFor(t,func()bool{return s.Snapshot().Invalid>=1})
	raw.Write(make([]byte,HeaderSize+1201))
	waitFor(t,func()bool{return s.Snapshot().Oversize>=1})
	if s.Snapshot().ToService!=3{t.Fatal("rejected data reached backend",s.Snapshot())}
}
