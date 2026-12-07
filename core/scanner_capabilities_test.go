package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func TestDetailedScannerControlledFixture(t *testing.T) {
	p,server:=testProfile(t)
	zone:="probe.example."
	addr:=dualDNS(t,dns.HandlerFunc(func(w dns.ResponseWriter,q *dns.Msg){
		if len(q.Question)!=1 {return}
		name:=strings.ToLower(q.Question[0].Name)
		if !strings.HasSuffix(name,zone){server.ServeDNS(w,q);return}
		r:=new(dns.Msg);r.SetReply(q);r.Authoritative=true
		if opt:=q.IsEdns0();opt!=nil{r.SetEdns0(opt.UDPSize(),false)}
		if name=="missing."+zone {r.Rcode=dns.RcodeNameError} else {
			data:="multidns-probe-v1"
			var size int
			if _,err:=fmt.Sscanf(name,"size-%d.",&size);err==nil {
				b:=make([]byte,size);for i:=range b{b[i]=byte('A'+i%26)};data=string(b)
			}
			var parts []string
			for len(data)>0 {n:=min(240,len(data));parts=append(parts,data[:n]);data=data[n:]}
			r.Answer=[]dns.RR{&dns.TXT{Hdr:dns.RR_Header{Name:q.Question[0].Name,Rrtype:dns.TypeTXT,Class:dns.ClassINET,Ttl:0},Txt:parts}}
		}
		r.Compress=true
		_ = w.WriteMsg(r)
	}))
	ctx,cancel:=context.WithTimeout(context.Background(),5*time.Second);defer cancel()
	r:=scanOne(ctx,ScanOptions{Profile:p,TimeoutMS:300,DiagnosticZone:zone,NSZone:zone,Checks:[]string{"TXT","RND","DPI","EDNS","NXD","E2E"}},addr,nil)
	for _,k:=range []string{"TXT","RND","DPI","EDNS","NXD","E2E"} {
		if r.Capabilities[k].Status!="pass" {t.Fatalf("%s: %+v",k,r)}
	}
	if r.Capabilities["NS"].Status!="untested"||!r.UDP||!r.TCP||!r.Tunnel||r.Capabilities["EDNS"].TXTBytes!=1024 {t.Fatalf("%+v",r)}
}

func TestDetailedScannerValidation(t *testing.T) {
	for _,o:=range []ScanOptions{
		{Checks:[]string{},Ranges:"127.0.0.1"},
		{Checks:[]string{"INVALID"},Ranges:"127.0.0.1"},
		{Checks:[]string{"TXT"},Ranges:"127.0.0.0/24"},
		{Checks:[]string{"TXT"},Ranges:"127.0.0.1",Workers:5},
		{Checks:[]string{"TXT"},Ranges:"127.0.0.1",DiagnosticZone:"bad zone"},
	} {if validateScanChecks(o)==nil {t.Fatalf("accepted %+v",o)}}
}
