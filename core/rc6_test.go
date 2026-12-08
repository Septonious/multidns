package core
import(
 "context"
 "net"
 "testing"
 "time"
 "github.com/Septonious/multidns/transport/v2/session"
)
func TestCancelledBridgeReleasesWorkersWithoutDestinationError(t *testing.T){
 s:=newV2Server("t.test","fixture-key-0123456789")
 defer s.cancel()
 m:=session.NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 st,_:=m.Open();other,_:=m.Open()
 dest,peer:=net.Pipe();defer peer.Close()
 done:=make(chan struct{})
 go func(){s.bridgeTCP(st,dest);close(done)}()
 st.Abort()
 select{case <-done:case <-time.After(2*time.Second):t.Fatal("copy workers leaked")}
 if s.destinationErrors.Load()!=0||s.bridgeCancelled.Load()!=1||s.streamBridgeErrors.Load()!=0{t.Fatal("cancellation misclassified")}
 if other.Context().Err()!=nil{t.Fatal("unrelated stream cancelled")}
 peer.SetReadDeadline(time.Now().Add(time.Second))
 if _,e:=peer.Read(make([]byte,1));e==nil{t.Fatal("destination socket left open")}
}
func TestDestinationFailureCountedOnce(t *testing.T){
 s:=newV2Server("t.test","fixture-key-0123456789");defer s.cancel()
 m:=session.NewMux(context.Background(),false,nil,nil,nil);defer m.Close()
 st,_:=m.Open()
 dest,peer:=net.Pipe()
 // Closing a pipe normally returns EOF to its reader; closing its own
 // endpoint causes a deterministic non-EOF read error.
 dest.Close();peer.Close()
 done:=make(chan struct{})
 go func(){s.bridgeTCP(st,dest);close(done)}()
 select{case <-done:case <-time.After(2*time.Second):t.Fatal("copy workers leaked")}
 if s.destinationErrors.Load()!=1||s.destinationBridgeErrors.Load()!=1||s.bridgeCancelled.Load()!=0{t.Fatal("destination failure misclassified",s.destinationErrors.Load(),s.destinationBridgeErrors.Load(),s.bridgeCancelled.Load())}
}
func TestCanonicalEndpointInventory(t *testing.T){
 s:=InspectEndpointList("192.0.2.1 192.0.2.1:53 [::ffff:192.0.2.1]:53 [2001:0db8:0:0::1]:53 2001:db8::1")
 if s.Unique!=2||s.Duplicates!=3||s.Invalid!=0{t.Fatal(s)}
}
