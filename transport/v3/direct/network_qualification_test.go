package direct

import (
	"bytes"
	"context"
	"crypto/tls"
	"io"
	"os"
	"sort"
	"testing"
	"time"
)

// Runs only in the isolated Linux network qualification job. No Internet
// endpoints are contacted. Real TCP sees the kernel's netem loss and delay.
func TestNetworkQualification(t *testing.T) {
	if os.Getenv("MULTIDNS_V3_NETEM") != "1" { t.Skip("requires isolated netem fixture") }
	ep, cfg, s, _ := fixture(t, 8, echo)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	payload := bytes.Repeat([]byte{0x17,0x24,0xab,0xd3}, 512*1024)
	conns := make([]*tls.Conn, 2)
	for i := range conns {
		c, err := Dial(ctx,ep,cfg,nil)
		if err != nil { t.Fatal(err) }
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(45*time.Second))
		conns[i] = c
	}
	ping, err := Dial(ctx,ep,cfg,nil)
	if err != nil { t.Fatal(err) }
	defer ping.Close()
	_ = ping.SetDeadline(time.Now().Add(45*time.Second))
	results := make(chan error,len(conns))
	start := time.Now()
	for _, c := range conns {
		go func(c *tls.Conn) {
			write := make(chan error,1)
			go func() { _, e := io.Copy(c, bytes.NewReader(payload)); if e == nil { e = c.CloseWrite() }; write <- e }()
			got,e := io.ReadAll(io.LimitReader(c,int64(len(payload)+1)))
			if e != nil { c.Close() }
			if w := <-write; e == nil { e = w }
			if e == nil && !bytes.Equal(got,payload) { e = io.ErrUnexpectedEOF }
			results <- e
		}(c)
	}
	var samples []time.Duration
	completed := 0
	var last time.Time
	for completed < len(conns) {
		select {
		case e := <-results:
			if e != nil { t.Fatal(e) }
			completed++
			last = time.Now()
		default:
			at := time.Now()
			if _, e := ping.Write([]byte{9}); e != nil { t.Fatal(e) }
			var b [1]byte
			if _, e := io.ReadFull(ping,b[:]); e != nil || b[0] != 9 { t.Fatal("echo",e) }
			samples = append(samples,time.Since(at))
			time.Sleep(10*time.Millisecond)
		}
	}
	if len(samples) == 0 { t.Fatal("no loaded samples") }
	var total time.Duration
	for _, rtt := range samples { total += rtt }
	sort.Slice(samples,func(i,j int)bool{return samples[i]<samples[j]})
	mean := total/time.Duration(len(samples))
	p95 := samples[(95*len(samples)+99)/100-1]
	rate := float64(len(payload)*len(conns)*8)/last.Sub(start).Seconds()/1e6
	t.Logf("kernel netem loopback: %.3f Mbps each way, mean=%s p95=%s max=%s n=%d",rate,mean,p95,samples[len(samples)-1],len(samples))
	if rate < 1.5 || mean >= 100*time.Millisecond { t.Fatal("network qualification gate failed") }
	if err := ping.CloseWrite(); err != nil { t.Fatal(err) }
	if _,err := io.Copy(io.Discard,ping); err != nil { t.Fatal(err) }
	for _,c := range conns { c.Close() }
	ping.Close()
	waitInactive(t,s)
}
