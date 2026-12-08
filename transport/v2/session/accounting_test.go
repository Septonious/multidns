package session

import("context";"testing";"time")

func TestStreamCancellationIndependentAndLifetimeAccounting(t *testing.T){
 a:=&Accounting{}
 m:=NewMuxWithAccounting(context.Background(),false,nil,nil,nil,a)
 defer m.Close()
 x,e:=m.Open();if e!=nil{t.Fatal(e)}
 y,e:=m.Open();if e!=nil{t.Fatal(e)}
 if _,e=x.Write([]byte("retire me"));e!=nil{t.Fatal(e)}
 x.Abort()
 select{case <-x.Context().Done():default:t.Fatal("stream cancellation missing")}
 if y.Context().Err()!=nil||m.Context().Err()!=nil{t.Fatal("unrelated stream cancelled")}
 q:=m.QueueSnapshot(time.Now())
 if q.AbortingStreams!=1||q.PendingBytes!=9{t.Fatal(q)}
 if _,e=m.Apply(encodeFrame(nil,frame{kind:resetAckFrame,id:x.ID()},false),time.Now());e!=nil{t.Fatal(e)}
 got:=a.Snapshot()
 if got.Opened!=2||got.Retired!=1||got.Aborted!=1||got.RetiredUnacked!=9||got.Submitted!=9||got.LocalResets!=1{t.Fatal(got)}
 m.Close()
 if y.Context().Err()==nil{t.Fatal("session close did not cancel stream")}
 got=a.Snapshot();if got.Retired!=2||got.RetiredUnacked!=9{t.Fatal(got)}
 m2:=NewMuxWithAccounting(context.Background(),false,nil,nil,nil,a);defer m2.Close()
 z,_:=m2.Open();z.Write([]byte("new"))
 if got:=a.Snapshot();got.Opened!=3||got.Submitted!=12{t.Fatal(got)}
}
func TestDatagramAccountingSeparateFromReliableBytes(t *testing.T){
 a:=&Accounting{}
 m:=NewMuxWithAccounting(context.Background(),false,nil,nil,nil,a);defer m.Close()
 x,_:=m.Open();d:=x.Datagrams()
 d.Write([]byte("datagram"))
 m.Build(100,time.Now(),time.Second,false)
 if s:=a.Snapshot();s.Submitted!=0||s.DatagramSubmitted!=8||s.DatagramFramed!=8{t.Fatal(s)}
 d.Write([]byte("expired"))
 m.Build(100,time.Now().Add(4*time.Second),time.Second,false)
 if s:=a.Snapshot();s.DatagramExpired!=7||s.DatagramFramed!=8{t.Fatal(s)}
 d.Write([]byte("retire"))
 m.Close()
 if s:=a.Snapshot();s.DatagramRetired!=6||s.DatagramSubmitted!=21{t.Fatal(s)}
}
