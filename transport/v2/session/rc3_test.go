package session
import("testing";"time";"io")
func TestQueueSnapshotAndCreditAccounting(t *testing.T){
 a,b,opened:=testMuxPair(t);now:=time.Now()
 x,e:=a.Open();if e!=nil{t.Fatal(e)}
 if _,e=x.Write([]byte("fixture"));e!=nil{t.Fatal(e)}
 q:=a.QueueSnapshot(now);if q.PendingBytes!=7||q.UnsentBytes!=7{t.Fatal(q)}
 transfer(t,a,b,100,now)
 q=a.QueueSnapshot(now);if q.OutstandingBytes!=7||q.UnsentBytes!=0{t.Fatal(q)}
 var y *Stream
 select{case y=<-opened:case <-time.After(time.Second):t.Fatal("missing peer")}
 q=b.QueueSnapshot(now);if q.ReadableBytes!=7{t.Fatal(q)}
 x.CloseWrite()
 transfer(t,a,b,100,now)
 y.SetReadDeadline(time.Now().Add(time.Second))
 if _,e=io.ReadAll(y);e!=nil{t.Fatal(e)}
 p:=b.Build(100,now,200*time.Millisecond,false)
 r,e:=a.Apply(p,now);if e!=nil||r.Acked!=7||r.Consumed!=7{t.Fatal(r,e)}
 q=a.QueueSnapshot(now);if q.PendingBytes!=0||q.OutstandingBytes!=0{t.Fatal(q)}
}
