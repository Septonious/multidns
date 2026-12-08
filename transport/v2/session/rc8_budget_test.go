package session

import(
 "context"
 "errors"
 "os"
 "testing"
 "time"
)
func TestRC8SharedBudgetDoesNotBlockShortWork(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 m.SetSendBudget(16,4)
 a,_:=m.Open();b,_:=m.Open()
 if n,e:=a.Write(make([]byte,20));n!=20||e!=nil{t.Fatal(n,e)}
 if n,e:=b.Write(make([]byte,4));n!=4||e!=nil{t.Fatal(n,e)}
 q:=m.QueueSnapshot(time.Now())
 if q.SharedPendingBytes!=16||q.PendingBytes!=24{t.Fatal(q)}
 now:=time.Now();_ = m.Build(100,now,time.Second,false)
 done:=make(chan error,1)
 _=b.SetWriteDeadline(time.Now().Add(time.Second))
 go func(){_,e:=b.Write([]byte{9});done<-e}()
 // B must be blocked by A's shared backlog, not by its own reserve.
 until:=time.Now().Add(500*time.Millisecond)
 for m.QueueSnapshot(time.Now()).SendBudgetWaits==0&&time.Now().Before(until){time.Sleep(time.Millisecond)}
 if m.QueueSnapshot(time.Now()).SendBudgetWaits==0{t.Fatal("writer did not block")}
 select{case e:=<-done:t.Fatal("shared budget not enforced",e);default:}
 // An ACK on A releases aggregate space and must wake B without requiring
 // an ACK or other signal on B.
 if _,e:=m.Apply(encodeFrame(nil,frame{kind:ackFrame,id:a.id,offset:8,consumed:8},false),now);e!=nil{t.Fatal(e)}
 select{case e:=<-done:if e!=nil{t.Fatal(e)};case <-time.After(time.Second):t.Fatal("cross-stream writer remained blocked")}
}
func TestRC8BudgetShrinkPreservesQueuedData(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 m.SetSendBudget(32,4)
 s,_:=m.Open()
 if _,e:=s.Write(make([]byte,36));e!=nil{t.Fatal(e)}
 m.SetSendBudget(8,4)
 q:=m.QueueSnapshot(time.Now());if q.PendingBytes!=36||q.SharedPendingBytes!=32{t.Fatal(q)}
 _=s.SetWriteDeadline(time.Now().Add(20*time.Millisecond))
 if n,e:=s.Write([]byte{1});n!=0||!errors.Is(e,os.ErrDeadlineExceeded){t.Fatal(n,e)}
 m.SetSendBudget(40,4);_=s.SetWriteDeadline(time.Now().Add(time.Second))
 if n,e:=s.Write([]byte{2});n!=1||e!=nil{t.Fatal(n,e)}
 if q:=m.QueueSnapshot(time.Now());q.PendingBytes!=37{t.Fatal(q)}
}
func TestRC8BudgetReleaseOnRetirement(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 m.SetSendBudget(8,2)
 a,_:=m.Open();b,_:=m.Open();_,_=a.Write(make([]byte,10));_,_=b.Write(make([]byte,2))
 done:=make(chan error,1)
 _=b.SetWriteDeadline(time.Now().Add(time.Second))
 go func(){_,e:=b.Write([]byte{1});done<-e}()
 until:=time.Now().Add(500*time.Millisecond)
 for m.QueueSnapshot(time.Now()).SendBudgetWaits==0&&time.Now().Before(until){time.Sleep(time.Millisecond)}
 if _,e:=m.Apply(encodeFrame(nil,frame{kind:resetFrame,id:a.id},false),time.Now());e!=nil{t.Fatal(e)}
 select{case e:=<-done:if e!=nil{t.Fatal(e)};case <-time.After(time.Second):t.Fatal("retirement did not wake writer")}
}
