package session

import(
 "context"
 "errors"
 "io"
 "testing"
 "time"
)
func TestInvalidStreamFrameIsolated(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 bad,_:=m.Open();good,_:=m.Open()
 b:=encodeFrame(nil,frame{kind:ackFrame,id:bad.ID(),offset:1},false)
 b=encodeFrame(b,frame{kind:dataFrame,id:good.ID(),data:[]byte("good")},true)
 if _,e:=m.Apply(b,time.Now());e!=nil{t.Fatal("session-wide failure",e)}
 if bad.Context().Err()==nil||good.Context().Err()!=nil||m.Context().Err()!=nil{t.Fatal("wrong cancellation scope")}
 good.SetReadDeadline(time.Now().Add(time.Second))
 p:=make([]byte,4)
 if _,e:=io.ReadFull(good,p);e!=nil||string(p)!="good"{t.Fatal(string(p),e)}
 if _,e:=bad.Read(p);!errors.Is(e,ErrProtocol){t.Fatal(e)}
 if m.account.Snapshot().ProtocolResets!=1{t.Fatal("missing reset cause")}
 // Structurally invalid packets still fail closed before applying frames.
 if _,e:=m.Apply([]byte{0},time.Now());!errors.Is(e,ErrFrame){t.Fatal(e)}
}
func TestInvalidFINAndCreditAreStreamLocal(t *testing.T){
 for _,f:=range []frame{{kind:finFrame,offset:window+1},{kind:dataFrame,offset:window,data:[]byte{1}}}{
  m:=NewMux(context.Background(),false,nil,nil,nil)
  bad,_:=m.Open();good,_:=m.Open()
  f.id=bad.ID()
  if _,e:=m.Apply(encodeFrame(nil,f,true),time.Now());e!=nil{t.Fatal(e)}
  if bad.Context().Err()==nil||good.Context().Err()!=nil{t.Fatal("wrong cancellation scope")}
  m.Close()
 }
}
