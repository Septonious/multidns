package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"flag"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Septonious/multidns/transport/v3/direct"
)

func main() {
	endpoint := flag.String("endpoint", "", "authorized literal UDP endpoint")
	user := flag.String("user", "", "eight-digit user ID")
	keyFile := flag.String("key-file", "", "private file containing 32 hex digits")
	count := flag.Int("count", 30, "number of echo probes (1..1000)")
	size := flag.Int("size", 64, "application bytes per probe (16..1200)")
	timeout := flag.Duration("timeout", time.Second, "reply deadline")
	interval := flag.Duration("interval", 100*time.Millisecond, "pause after each probe")
	flag.Parse()
	uid, err := direct.ParseUserID(*user)
	if err != nil { log.Fatal(err) }
	if *count < 1 || *count > 1000 || *size < 16 || *size > direct.DefaultPayloadSize ||
		*timeout < 10*time.Millisecond || *timeout > 10*time.Second || *interval < 0 || *interval > 10*time.Second {
		log.Fatal("invalid echo settings")
	}
	f, err := os.Open(*keyFile)
	if err != nil { log.Fatal("cannot read private credential file") }
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128 {
		f.Close(); log.Fatal("invalid private credential file permissions or size")
	}
	raw, err := io.ReadAll(io.LimitReader(f, 129)); f.Close()
	if err != nil { log.Fatal("cannot read private credential") }
	key, err := direct.ParseKey(strings.TrimSpace(string(raw)))
	clear(raw)
	if err != nil { log.Fatal(err) }
	ep, err := netip.ParseAddrPort(*endpoint)
	if err != nil { log.Fatal("invalid UDP endpoint") }
	c, err := direct.DialUDP(ep, uid, key, direct.DefaultPayloadSize)
	if err != nil { log.Fatal(err) }
	defer c.Close()
	sent, received := make([]byte,*size), make([]byte,direct.DefaultPayloadSize)
	samples := make([]float64,0,*count)
	failures, mismatches := 0,0
	for i:=0;i<*count;i++ {
		if _,err:=rand.Read(sent); err!=nil { log.Fatal(err) }
		start:=time.Now()
		if err:=c.SetReadDeadline(start.Add(*timeout)); err!=nil { log.Fatal(err) }
		if err:=c.Send(sent); err!=nil { failures++; time.Sleep(*interval); continue }
		for {
			n,err:=c.Receive(received)
			if err!=nil {
				failures++
				if e,ok:=err.(net.Error); !ok || !e.Timeout() { log.Print("UDP receive error") }
				break
			}
			if !bytes.Equal(sent,received[:n]) { mismatches++; continue }
			samples=append(samples,float64(time.Since(start))/float64(time.Millisecond)); break
		}
		time.Sleep(*interval)
	}
	sort.Float64s(samples)
	report:=map[string]any{"sent":*count,"delivered":len(samples),"failed":failures,"unmatched":mismatches,"payload_bytes":*size,"rtt_ms":samples,"rejected":c.Snapshot()}
	if len(samples)>0 { for _,p:=range []int{50,95,99} { report[map[int]string{50:"p50_ms",95:"p95_ms",99:"p99_ms"}[p]]=samples[(p*len(samples)+99)/100-1] } }
	json.NewEncoder(os.Stdout).Encode(report)
	if len(samples)==0 { os.Exit(1) }
}
