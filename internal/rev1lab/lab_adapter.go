package core

import (
 "context"
 "encoding/binary"
 "fmt"
 "net"
 "strings"

 "github.com/miekg/dns"
)

// The historical frame codec is used only in memory in this adapter. The
// external callback must authenticate and encrypt the compact request.
const LabRequestHeader=13
const LabDomain="rc9.rev1.test"

type LabExchange func(context.Context,string,string,[]byte)([]byte,error)

func localEndpoint(endpoint string)bool{
 h,_,e:=net.SplitHostPort(endpoint)
 return e==nil&&net.ParseIP(h)!=nil&&net.ParseIP(h).IsLoopback()
}
func NewLabClient(ctx context.Context,p Profile,protector Protector,exchange LabExchange,upload,download int)(*Client,error){
 if exchange==nil||p.Domain!=LabDomain||upload<32||download<32||p.Automatic{return nil,fmt.Errorf("invalid RC9 local fixture")}
 if e:=p.Validate();e!=nil{return nil,e}
 for _,ep:=range p.ResolverPool(){if !localEndpoint(ep){return nil,fmt.Errorf("RC9 experiment requires loopback resolvers")}}
 return newClientContext(ctx,p,protector,exchange,upload,download)
}
func (c *Client)exchangeLabDNS(ctx context.Context,m *dns.Msg,addr,network string)(*dns.Msg,error,<-chan struct{}){
 if !localEndpoint(addr){return nil,fmt.Errorf("nonlocal RC9 resolver"),finishedDNS}
 f,e:=extract(m,c.Profile.Domain,c.Profile.Key);if e!=nil{return nil,e,finishedDNS}
 b:=make([]byte,LabRequestHeader,LabRequestHeader+len(f.Data))
 b[0]=f.Op;binary.BigEndian.PutUint32(b[1:5],f.Stream);binary.BigEndian.PutUint32(b[5:9],f.Seq);binary.BigEndian.PutUint32(b[9:13],f.Ack)
 b=append(b,f.Data...)
 if strings.HasPrefix(network,"tcp"){network="tcp"}else{network="udp"}
 answer,e:=c.labExchange(ctx,addr,network,b)
 if e!=nil{return nil,e,finishedDNS}
 if len(answer)==0{return nil,fmt.Errorf("empty authenticated RC9 reply"),finishedDNS}
 f.Data=answer
 return response(m,f,c.Profile.Key),nil,finishedDNS
}

// A session-scoped historical engine. The caller owns authenticated session
// lifetime. No legacy DNS authentication is accepted by the external server.
type LabServer struct{ engine *Server; ctx context.Context; cancel context.CancelFunc }
func NewLabServer(ctx context.Context,download int)(*LabServer,error){
 if download<32||download>chunkSize{return nil,fmt.Errorf("invalid RC9 download size")}
 s,e:=NewServer(LabDomain,"local-memory-codec-only");if e!=nil{return nil,e}
 s.lab=true;s.readSize=download
 ctx,cancel:=context.WithCancel(ctx);go s.Cleanup(ctx)
 return &LabServer{s,ctx,cancel},nil
}
func(s *LabServer)Close(){s.cancel()}
func(s *LabServer)Handle(sessionID uint64,b []byte,replyRoom int)([]byte,error){
 if s.ctx.Err()!=nil{return nil,net.ErrClosed}
 if len(b)<LabRequestHeader||len(b)>4096||sessionID==0{return nil,fmt.Errorf("invalid RC9 request")}
 f:=frame{Op:b[0],Session:sessionID,Stream:binary.BigEndian.Uint32(b[1:5]),Seq:binary.BigEndian.Uint32(b[5:9]),Ack:binary.BigEndian.Uint32(b[9:13]),Data:b[13:]}
 if f.Op!=opProbe&&(f.Op<opOpen||f.Op>opFlush||f.Stream==0){return nil,fmt.Errorf("invalid RC9 operation")}
 if f.Op==opOpen{
  target:=strings.TrimPrefix(string(f.Data),"udp:")
  if !localEndpoint(target){return []byte{statusError},nil}
  // Do not negotiate a larger receive chunk than the authenticated adapter
  // can deliver. Smaller MTU fixtures must opt for a smaller read size.
  if int(f.Seq>>8)>s.engine.readSize{f.Seq=(f.Seq&255)|uint32(s.engine.readSize)<<8}
 }
 data:=s.engine.handle(f)
 if len(data)>replyRoom{return nil,fmt.Errorf("RC9 reply exceeds authenticated capacity")}
 return data,nil
}
