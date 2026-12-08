package wire

import (
	"bytes"
	"errors"
	"math"
	"testing"

	"github.com/Septonious/multidns/transport/v3/identity"
)

func testContext() Context {
	return Context{Slot:17, Identity:identity.Header{User:10000001,Session:1}, Key:[32]byte{1,2,3}, NoncePrefix:[8]byte{4,5}}
}

func TestEnvelope(t *testing.T) {
	s,err:=NewSender(testContext()); if err!=nil {t.Fatal(err)}
	r,err:=NewReceiver(testContext()); if err!=nil {t.Fatal(err)}
	p:=[]byte("hello")
	b,err:=s.Seal(p); if err!=nil {t.Fatal(err)}
	if len(b)!=len(p)+Overhead {t.Fatalf("overhead %d",len(b)-len(p))}
	got,err:=r.Open(b); if err!=nil || !bytes.Equal(got,p) {t.Fatalf("%q %v",got,err)}
	if _,err=r.Open(b); !errors.Is(err,ErrReplay) {t.Fatal(err)}
}

func TestTamperDoesNotAdvanceReplayState(t *testing.T) {
	s,_:=NewSender(testContext()); r,_:=NewReceiver(testContext())
	b,_:=s.Seal([]byte{7})
	bad:=append([]byte(nil),b...); bad[15]^=0x40
	if _,err:=r.Open(bad); !errors.Is(err,ErrPacket) {t.Fatal(err)}
	if _,err:=r.Open(b); err!=nil {t.Fatal(err)}
}

func TestReorderingAndOldPacket(t *testing.T) {
	s,_:=NewSender(testContext()); r,_:=NewReceiver(testContext())
	old,_:=s.Seal(nil); a,_:=s.Seal([]byte{1}); b,_:=s.Seal([]byte{2})
	if _,err:=r.Open(b); err!=nil {t.Fatal(err)}
	if _,err:=r.Open(a); err!=nil {t.Fatal(err)}
	for range replaySize { b,_=s.Seal(nil) }
	if _,err:=r.Open(b); err!=nil {t.Fatal(err)}
	if _,err:=r.Open(old); !errors.Is(err,ErrReplay) {t.Fatal(err)}
}

func TestExhaustionAndBounds(t *testing.T) {
	s,_:=NewSender(testContext()); r,_:=NewReceiver(testContext())
	if _,err:=s.Seal(make([]byte,MaxPlaintext+1)); !errors.Is(err,ErrPacket){t.Fatal(err)}
	if _,err:=r.Open([]byte{1}); !errors.Is(err,ErrPacket){t.Fatal(err)}
	s.next=math.MaxUint32
	if _,err:=s.Seal(nil);err!=nil {t.Fatal(err)}
	if _,err:=s.Seal(nil); !errors.Is(err,ErrExhausted){t.Fatal(err)}
}

func FuzzOpen(f *testing.F) {
	f.Add([]byte{1,2,3})
	s,_:=NewSender(testContext()); b,_:=s.Seal([]byte("fixture")); f.Add(b)
	f.Fuzz(func(t *testing.T,b []byte){ r,_:=NewReceiver(testContext()); _,_=r.Open(b) })
}

func TestRejectLegacyContextAndInvalidBinding(t *testing.T) {
 c:=testContext();c.Identity=identity.Header{}
 if _,err:=NewSender(c);!errors.Is(err,ErrPacket){t.Fatal("accepted legacy envelope",err)}
 if _,err:=NewReceiver(c);!errors.Is(err,ErrPacket){t.Fatal("accepted legacy receiver",err)}
 s,_:=NewSender(testContext());r,_:=NewReceiver(testContext())
 if _,err:=s.SealBound(nil,[]byte{1});!errors.Is(err,ErrPacket){t.Fatal("invalid binding",err)}
 b,_:=s.Seal(nil)
 if _,err:=r.OpenBound(b,[]byte{1});!errors.Is(err,ErrPacket){t.Fatal("invalid binding",err)}
 if _,err:=r.Open(b);err!=nil{t.Fatal(err)}
}
