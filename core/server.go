package core

import (
 "context"
 "io"
 "fmt"

 "github.com/miekg/dns"
)

// A server instance accepts exactly one configured protocol. No downgrade.
type Server struct {
 Domain,Key string
 v2 *v2Server
}

func NewServer(domain,key string)(*Server,error){
 p:=Profile{Domain:domain,Key:key,Groups:[]Group{{Resolvers:[]string{"127.0.0.1"}}}}
 if e:=p.Validate();e!=nil{return nil,e}
 if p.Domain==RC9LabDomain{return nil,fmt.Errorf("RC9 lab requires Rev3 credentials")}
 return &Server{Domain:p.Domain,Key:p.Key,v2:newV2Server(p.Domain,p.Key)},nil
}

func(s *Server)ServeDNS(w dns.ResponseWriter,m *dns.Msg){
 if s.Domain==RC9LabDomain&&!rc9Loopback(w.RemoteAddr().String()){r:=new(dns.Msg);r.SetRcode(m,dns.RcodeRefused);_ = w.WriteMsg(r);return}
 if kind:=v2Kind(m);kind!=""{
  rev3:=kind==v3DataLabel||kind==v3HelloLabel||kind==v3DiagnosticLabel
  if rev3==(s.v2.users!=nil){s.v2.serve(w,m,kind);return}
 }
 r:=new(dns.Msg);r.SetRcode(m,dns.RcodeRefused);_ = w.WriteMsg(r)
}

func(s *Server)Cleanup(ctx context.Context){s.v2.cleanup(ctx)}

func writeFull(w io.Writer,b []byte)error{
 for len(b)>0{
  n,e:=w.Write(b)
  if e!=nil{return e}
  if n<=0||n>len(b){return io.ErrShortWrite}
  b=b[n:]
 }
 return nil
}
