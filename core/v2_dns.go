package core

import (
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"

	"github.com/Septonious/multidns/transport/v2/wire"
	"github.com/miekg/dns"
)

const (
	v2DataLabel = "v2"
	v2HelloLabel = "v2h"
	v2DiagnosticLabel = "v2p"
	v3DataLabel = "v3"
	v3HelloLabel = "v3h"
	v3DiagnosticLabel = "v3p"
	v2MaxTXT = 1024
	v2ResolverHeadroom = 20
	// Optional authenticated receive-size constraint. It is not a mandatory
	// field and is only emitted for a path with a smaller configured limit.
	v2LimitFrame = 9
)

var encoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
var errV2DNS=errors.New("invalid v2 DNS exchange")

func v2Query(label string,packet []byte,domain string,mtu int)(*dns.Msg,error){
	if !validDNSLabel(label)||len(packet)==0{return nil,errV2DNS}
	text:=encoding.EncodeToString(packet)
	var name strings.Builder
	name.WriteString(label);name.WriteByte('.')
	for len(text)>0{
		n:=min(63,len(text));name.WriteString(text[:n]);name.WriteByte('.');text=text[n:]
	}
	name.WriteString(domain);name.WriteByte('.')
	if name.Len()>254{return nil,errV2DNS}
	m:=new(dns.Msg);m.SetQuestion(name.String(),dns.TypeTXT)
	m.SetEdns0(uint16(max(512,min(1232,mtu))),false)
	return m,nil
}
func validDNSLabel(label string) bool {
 switch label { case v2DataLabel,v2HelloLabel,v2DiagnosticLabel,v3DataLabel,v3HelloLabel,v3DiagnosticLabel:return true };return false
}
func v2UploadCapacity(domain string)int{return dnsUploadCapacity(domain,v2DataLabel,wire.Overhead)}
func v3UploadCapacity(domain string)int{return dnsUploadCapacity(domain,v3DataLabel,wire.V3Overhead)}
func dnsUploadCapacity(domain,label string,overhead int)int{
	lo,hi:=0,160
	for lo<hi{
		mid:=(lo+hi+1)/2
		if _,e:=v2Query(label,make([]byte,overhead+mid),domain,1232);e==nil{lo=mid}else{hi=mid-1}
	}
	return lo
}
func v2Kind(m *dns.Msg)string{
	if len(m.Question)!=1{return ""}
	first,_,ok:=strings.Cut(strings.ToLower(m.Question[0].Name),".")
	if ok&&validDNSLabel(first){return first}
	return ""
}
func v2Extract(m *dns.Msg,domain,label string)([]byte,error){
	if m.Response||m.Opcode!=dns.OpcodeQuery||len(m.Question)!=1||
		m.Question[0].Qtype!=dns.TypeTXT||m.Question[0].Qclass!=dns.ClassINET{return nil,errV2DNS}
	name:=strings.ToLower(m.Question[0].Name)
	suffix:="."+domain+"."
	if !strings.HasPrefix(name,label+".")||!strings.HasSuffix(name,suffix){return nil,errV2DNS}
	text:=strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(name,label+"."),suffix),".","")
	b,e:=encoding.DecodeString(text)
	if e!=nil||len(b)==0||encoding.EncodeToString(b)!=text{return nil,errV2DNS}
	return b,nil
}
func v2Reply(req *dns.Msg,packet []byte)*dns.Msg{
	m:=new(dns.Msg);m.SetReply(req);m.Compress=true;m.Authoritative=true
	if opt:=req.IsEdns0();opt!=nil{m.SetEdns0(uint16(max(512,min(1232,int(opt.UDPSize())))),false)}
	text:=base64.RawStdEncoding.EncodeToString(packet)
	parts:=make([]string,0,5)
	for len(text)>0{n:=min(255,len(text));parts=append(parts,text[:n]);text=text[n:]}
	m.Answer=[]dns.RR{&dns.TXT{Hdr:dns.RR_Header{Name:req.Question[0].Name,Rrtype:dns.TypeTXT,Class:dns.ClassINET,Ttl:0},Txt:parts}}
	return m
}
func v2DNSLimit(req *dns.Msg)int{
	if opt:=req.IsEdns0();opt!=nil{return max(512,min(1232,int(opt.UDPSize())))}
	return 512
}
// Account for the exact question, compression, OPT and each TXT length octet.
// Leave measured intermediary overhead headroom; 1024 is an encoded TXT
// compatibility ceiling from the small-query probe, not decoded goodput.
func v2ReplyCapacity(req *dns.Msg,mtu,txtLimit,rawLimit int)int{
 limit:=min(v2DNSLimit(req),mtu)-v2ResolverHeadroom
 lo,hi:=0,min(rawLimit,base64.RawStdEncoding.DecodedLen(min(v2MaxTXT,txtLimit)))
 if hi<=0{return 0}
 // The compressed question/answer owner and EDNS record are invariant
 // with respect to TXT content. Pack a one-byte reference to determine
 // the exact fixed cost, then account for Base64 and each TXT length octet.
 sample,e:=v2Reply(req,[]byte{0}).Pack()
 if e!=nil{return 0}
 fixed:=len(sample)-3 // two Base64 characters and one length octet
 for lo<hi{
  mid:=(lo+hi+1)/2
  chars:=base64.RawStdEncoding.EncodedLen(mid)
  wireSize:=fixed+chars+(chars+254)/255
  if wireSize<=limit&&chars<=txtLimit{lo=mid}else{hi=mid-1}
 }
 return lo
}
// The physical exchange has already checked the DNS transaction ID and
// source socket. A malformed or unrelated reply cannot change the carrier.
func matchedTruncation(req,r *dns.Msg)bool{
 return req!=nil&&r!=nil&&r.Response&&r.Opcode==dns.OpcodeQuery&&
  r.Truncated&&r.Rcode==dns.RcodeSuccess&&len(req.Question)==1&&len(r.Question)==1&&
  strings.EqualFold(req.Question[0].Name,r.Question[0].Name)&&
  r.Question[0].Qtype==req.Question[0].Qtype&&r.Question[0].Qclass==req.Question[0].Qclass
}

func v2ParseReply(req,r *dns.Msg)([]byte,error){
	if r==nil||!r.Response||r.Opcode!=dns.OpcodeQuery||r.Truncated||r.Rcode!=dns.RcodeSuccess||
		len(r.Question)!=1||!strings.EqualFold(r.Question[0].Name,req.Question[0].Name)||
		r.Question[0].Qtype!=dns.TypeTXT||r.Question[0].Qclass!=dns.ClassINET{return nil,errV2DNS}
	var text string;found:=false
	for _,rr:=range r.Answer{
		t,ok:=rr.(*dns.TXT)
		if !ok||t.Hdr.Class!=dns.ClassINET||!strings.EqualFold(t.Hdr.Name,req.Question[0].Name){continue}
		if found{return nil,errV2DNS};found=true;text=strings.Join(t.Txt,"")
	}
	if !found||len(text)>v2MaxTXT{return nil,errV2DNS}
	b,e:=base64.RawStdEncoding.Strict().DecodeString(text)
	if e!=nil||len(b)==0{return nil,errV2DNS}
	return b,nil
}
func v2LimitPrefix(payload []byte,rawLimit int)[]byte{
	b:=[]byte{v2LimitFrame,byte(rawLimit>>8),byte(rawLimit)}
	return append(b,payload...)
}
func v2SplitLimit(payload []byte)([]byte,int,error){
	if len(payload)==0||payload[0]!=v2LimitFrame{return payload,1000,nil}
	if len(payload)<3{return nil,0,errV2DNS}
	n:=int(binary.BigEndian.Uint16(payload[1:3]))
	if n<wire.Overhead||n>1000{return nil,0,errV2DNS}
	return payload[3:],n,nil
}
