package core
import("bytes";"io";"sync/atomic";"testing")
func TestDestinationSocketAccounting(t *testing.T){
 var written,read atomic.Uint64
 var sink bytes.Buffer
 n,e:=io.Copy(destinationWriter{&sink,&written},destinationReader{bytes.NewReader([]byte("fixture")), &read})
 if e!=nil||n!=7||written.Load()!=7||read.Load()!=7||sink.String()!="fixture"{t.Fatal(n,e,written.Load(),read.Load())}
}
