package session

import (
 "bytes"
 "context"
 "testing"
 "time"
)

func TestRC7ObsoleteExactRetry(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 s,_:=m.Open();now:=time.Now()
 if _,e:=s.Write(bytes.Repeat([]byte{7},64));e!=nil{t.Fatal(e)}
 p:=m.Build(100,now,time.Second,false)
 if !m.NeedsPacketRecovery(p){t.Fatal("unacknowledged packet discarded")}
 // An ACK from another successfully received response covers the old data.
 if _,e:=m.Apply(encodeFrame(nil,frame{kind:ackFrame,id:s.id,offset:64,consumed:64},false),now);e!=nil{t.Fatal(e)}
 if m.NeedsPacketRecovery(p){t.Fatal("already delivered data still needs retry")}
 if !m.NeedsPacketRecovery(encodeFrame(nil,frame{kind:ackFrame,id:s.id},false)){t.Fatal("lost control must still recover")}
 if m.NeedsPacketRecovery(nil){t.Fatal("empty packet recovery")}
}
func TestRC7SelectiveAckAndPartialRecovery(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 s,_:=m.Open();now:=time.Now()
 if _,e:=s.Write(bytes.Repeat([]byte{1},200));e!=nil{t.Fatal(e)}
 first:=m.Build(50,now,time.Second,false)
 second:=m.Build(50,now,time.Second,false)
 fs,e:=decodeFrames(second);if e!=nil||len(fs)!=1{t.Fatal(e,fs)}
 r:=interval{fs[0].offset,fs[0].offset+uint64(len(fs[0].data))}
 if _,e=m.Apply(encodeFrame(nil,frame{kind:ackFrame,id:s.id,ranges:[]interval{r}},false),now);e!=nil{t.Fatal(e)}
 if !m.NeedsPacketRecovery(first)||m.NeedsPacketRecovery(second){t.Fatal("selective delivery not respected")}
}
func TestRC7ResidualSpaceDoesNotBlockShorterFrame(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 a,_:=m.Open();b,_:=m.Open()
 // A long offset needs a larger DATA header; B fits the same remaining room.
 m.mu.Lock()
 a.txBase=1<<35;a.txNext=a.txBase;a.txEnd=a.txBase;a.peerConsumed=a.txBase
 m.mu.Unlock()
 _,_=a.Write([]byte{1});_,_=b.Write([]byte{2})
 p:=m.Build(5,time.Now(),time.Second,false)
 fs,e:=decodeFrames(p);if e!=nil||len(fs)!=1||fs[0].id!=b.id||!bytes.Equal(fs[0].data,[]byte{2}){t.Fatal(fs,e)}
 q:=m.QueueSnapshot(time.Now())
 if q.UnsentBytes!=1||q.SendReadyStreams!=1{t.Fatal(q)}
}
