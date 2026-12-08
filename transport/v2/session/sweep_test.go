package session
import("context";"testing";"time")
func TestSweepRetiresAbandonedStreamWithoutTraffic(t *testing.T){
 m:=NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 s,e:=m.Open();if e!=nil{t.Fatal(e)}
 s.Abort()
 m.Sweep(time.Now().Add(6*time.Second))
 if m.Pending(){t.Fatal("abandoned stream retained")}
}
