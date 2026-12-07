package core

import (
 "context"
 "io"

 "github.com/miekg/dns"
)

// Server accepts only protocol v2. The former wire format is not negotiated.
type Server struct {
 Domain,Key string
 v2 *v2Server
}

func NewServer(domain,key string)(*Server,error){
 p:=Profile{Domain:domain,Key:key,Groups:[]Group{{Resolvers:[]string{"127.0.0.1"}}}}
 if e:=p.Validate();e!=nil{return nil,e}
 return &Server{Domain:p.Domain,Key:p.Key,v2:newV2Server(p.Domain,p.Key)},nil
}

func(s *Server)ServeDNS(w dns.ResponseWriter,m *dns.Msg){
 if kind:=v2Kind(m);kind!=""{s.v2.serve(w,m,kind);return}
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
