package core

import (
	"bytes"
	"testing"

	"github.com/Septonious/multidns/transport/v2/wire"
)

func TestV2ExactDNSBudgets(t *testing.T){
	const domain="t.fixture.example"
	maxUp:=v2UploadCapacity(domain)
	if maxUp<=uploadCapacity(Profile{Domain:domain,Key:"fixture-key-0123456789"}){t.Fatal("v2 envelope did not increase name capacity")}
	for _,mtu:=range []int{512,896,1232}{
		for _,n:=range []int{0,maxUp/2,maxUp}{
			packet:=bytes.Repeat([]byte{123},wire.Overhead+n)
			q,e:=v2Query(v2DataLabel,packet,domain,mtu);if e!=nil{t.Fatal(e)}
			got,e:=v2Extract(q,domain,v2DataLabel);if e!=nil||!bytes.Equal(got,packet){t.Fatal(e)}
			capacity:=v2ReplyCapacity(q,mtu,1024,1000)
			if capacity<wire.Overhead{t.Fatal("insufficient response budget")}
			r:=v2Reply(q,make([]byte,capacity));b,e:=r.Pack()
			if e!=nil||len(b)>mtu-v2ResolverHeadroom{t.Fatal(len(b),mtu,e)}
			got,e=v2ParseReply(q,r);if e!=nil||len(got)!=capacity{t.Fatal(e)}
		}
	}
}
