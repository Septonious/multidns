package session

import (
	"bytes"
	"testing"
	"time"

	"github.com/Septonious/multidns/transport/v2/wire"
)

func TestHandshakeAndDirectionalKeys(t *testing.T){
	const key="test-only-high-entropy-placeholder"
	now:=time.Unix(1000,0)
	h,e:=NewHello(key,"fixture.test",500,now);if e!=nil{t.Fatal(e)}
	parsed,e:=ParseHello(key,"fixture.test",h.Packet[:],now);if e!=nil||parsed!=h{t.Fatal(e)}
	w,server,e:=NewWelcome(key,"fixture.test",parsed,5);if e!=nil{t.Fatal(e)}
	client,e:=AcceptWelcome(key,"fixture.test",h,w);if e!=nil{t.Fatal(e)}
	if client.Send!=server.Receive||client.Receive!=server.Send||client.Send==client.Receive{t.Fatal("directional keys")}
	s,_:=wire.NewSender(client.Send);r,_:=wire.NewReceiver(server.Receive)
	b,_:=s.Seal([]byte("fixture"));p,e:=r.Open(b);if e!=nil||!bytes.Equal(p,[]byte("fixture")){t.Fatal(e)}
	if _,e:=ParseHello(key,"other.test",h.Packet[:],now);e==nil{t.Fatal("domain binding")}
	if _,e:=ParseHello(key,"fixture.test",h.Packet[:],now.Add(91*time.Second));e==nil{t.Fatal("expired hello")}
	w[3]^=1
	if _,e:=AcceptWelcome(key,"fixture.test",h,w);e==nil{t.Fatal("tampered welcome")}
}

func TestFreshTranscriptChangesKeys(t *testing.T){
	const key="test-only-high-entropy-placeholder"
	h,_:=NewHello(key,"fixture.test",500,time.Now())
	_,a,_:=NewWelcome(key,"fixture.test",h,1)
	_,b,_:=NewWelcome(key,"fixture.test",h,1)
	if a==b{t.Fatal("reused session keys")}
}
