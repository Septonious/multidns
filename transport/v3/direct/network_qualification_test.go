package direct

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"
)

// Controlled echo, not a one-way throughput test. Each unique echoed payload
// proves arrival at the fixed service and subsequent receipt by the client.
func TestPacedEchoQualification(t *testing.T) {
	ep,s,_:=udpFixture(t,8)
	c,err:=DialUDP(ep,userA,testKey(7),1200);if err!=nil{t.Fatal(err)}
	defer c.Close()
	ping,err:=DialUDP(ep,userB,testKey(8),1200);if err!=nil{t.Fatal(err)}
	defer ping.Close()
	const count=1800
	const spacing=1700*time.Microsecond
	const duration=count*spacing
	var before,after runtime.MemStats
	runtime.ReadMemStats(&before)
	start:=time.Now().Add(100*time.Millisecond)
	end:=start.Add(duration)
	got:=make([]bool,count)
	times:=make([]time.Time,count)
	var wg sync.WaitGroup
	var sent,delivered int
	var samples []time.Duration
	var pings []time.Duration
	var pingFailures int
	var readErr error
	wg.Add(1)
	go func(){
		defer wg.Done()
		buf:=make([]byte,1200)
		c.SetReadDeadline(end.Add(time.Second))
		for {
			n,e:=c.Receive(buf)
			if e!=nil{var ne net.Error;if !errors.As(e,&ne)||!ne.Timeout(){readErr=e};return}
			if n!=1200{readErr=errors.New("wrong payload size");return}
			i:=int(binary.BigEndian.Uint32(buf))
			if i<0||i>=count||got[i]||!bytes.Equal(buf[4:],bytes.Repeat([]byte{byte(i)},1196)){
				readErr=errors.New("duplicate or corrupt echo");return
			}
			got[i]=true
			delivered++
			// Count only delivery within the offered interval for the gate.
			times[i]=time.Now()
		}
	}()
	wg.Add(1)
	go func(){
		defer wg.Done()
		buf:=make([]byte,1200)
		for next:=start;next.Before(end);next=next.Add(100*time.Millisecond){
			time.Sleep(time.Until(next))
			p:=make([]byte,16);binary.BigEndian.PutUint64(p,uint64(next.UnixNano()))
			at:=time.Now()
			if ping.Send(p)!=nil{pingFailures++;continue}
			ping.SetReadDeadline(at.Add(500*time.Millisecond))
			for {
				n,e:=ping.Receive(buf)
				if e!=nil{pingFailures++;break}
				if bytes.Equal(p,buf[:n]){pings=append(pings,time.Since(at));break}
			}
		}
	}()
	payload:=make([]byte,1200)
	attempts:=make([]time.Time,count)
	for i:=0;i<count;i++ {
		at:=start.Add(time.Duration(i)*spacing)
		time.Sleep(time.Until(at))
		// Do not catch up by emitting a large burst if scheduling was late.
		if time.Now().After(at.Add(spacing)){continue}
		binary.BigEndian.PutUint32(payload,uint32(i))
		for j:=4;j<len(payload);j++{payload[j]=byte(i)}
		attempts[i]=time.Now()
		if e:=c.Send(payload);e==nil{sent++}
	}
	wg.Wait()
	if readErr!=nil{t.Fatal(readErr)}
	inWindow:=0
	for i,ok:=range got{
		if !ok{continue}
		if times[i].Before(end){inWindow++}
		if !attempts[i].IsZero(){samples=append(samples,times[i].Sub(attempts[i]))}
	}
	runtime.ReadMemStats(&after)
	rate:=float64(inWindow*1200*8)/duration.Seconds()/1e6
	q:=func(a []time.Duration,p int)time.Duration{
		if len(a)==0{return 0}
		sort.Slice(a,func(i,j int)bool{return a[i]<a[j]})
		return a[(p*len(a)+99)/100-1]
	}
	t.Logf("echo offered=%d sent=%d delivered=%d in-window=%d loss=%.2f%% verified duplex echo=%.3f Mbps per direction; bulk p50=%s p95=%s p99=%s; interactive n=%d failures=%d p50=%s p95=%s p99=%s; heap before=%d after=%d; server=%+v",
		count,sent,delivered,inWindow,100*float64(count-delivered)/count,rate,q(samples,50),q(samples,95),q(samples,99),len(pings),pingFailures,q(pings,50),q(pings,95),q(pings,99),before.HeapAlloc,after.HeapAlloc,s.Snapshot())
	if len(pings)<10||pingFailures>2||q(pings,95)>500*time.Millisecond||rate<5 {
		t.Fatal("declared paced echo gate failed")
	}
}

// Netem affects all loopback packets in this fixture, including the backend
// hop. It is intentionally not presented as a matched real Internet path.
func TestNetworkQualification(t *testing.T) {
	if os.Getenv("MULTIDNS_V3_NETEM")!="1"{t.Skip("requires isolated netem fixture")}
	TestPacedEchoQualification(t)
}
