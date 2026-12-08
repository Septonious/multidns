package core

import(
 "context"
 "errors"
 "net"
 "strings"
 "sync"
 "time"

 "github.com/miekg/dns"
)

type pendingDNS struct{
 question string
 answer chan *dns.Msg
}
type dnsSocket struct{
 conn net.Conn
 mu,writeMu sync.Mutex
 pending map[uint16]pendingDNS
 next uint16
 done chan struct{}
 once sync.Once
}
func(s *dnsSocket)close(){
 s.once.Do(func(){close(s.done);_ = s.conn.Close()})
}
func(s *dnsSocket)read(){
 defer s.close()
 buffer:=make([]byte,4096)
 for{
  n,e:=s.conn.Read(buffer);if e!=nil{return}
  r:=new(dns.Msg);if r.Unpack(buffer[:n])!=nil||!r.Response{continue}
  s.mu.Lock();p,ok:=s.pending[r.Id];s.mu.Unlock()
  if !ok{continue}
  match:=len(r.Question)==1&&r.Question[0].Qtype==dns.TypeTXT&&r.Question[0].Qclass==dns.ClassINET&&strings.EqualFold(r.Question[0].Name,p.question)
  if !match&&!(r.Truncated&&len(r.Question)==0){continue}
  select{case p.answer<-r:default:}
 }
}
func(c *Client)socket(ctx context.Context,ep string)(*dnsSocket,error){
 c.socketsMu.Lock()
 if s:=c.sockets[ep];s!=nil{
  select{case <-s.done:delete(c.sockets,ep);default:c.socketsMu.Unlock();return s,nil}
 }
 epoch:=c.socketEpoch
 c.socketsMu.Unlock()
 conn,e:=c.dialer.DialContext(ctx,"udp",ep);if e!=nil{return nil,e}
 if u,ok:=conn.(*net.UDPConn);ok{_ = u.SetReadBuffer(256<<10);_ = u.SetWriteBuffer(256<<10)}
 s:=&dnsSocket{conn:conn,pending:map[uint16]pendingDNS{},done:make(chan struct{}),next:dns.Id()}
 c.socketsMu.Lock();defer c.socketsMu.Unlock()
 if c.ctx.Err()!=nil||c.socketEpoch!=epoch{conn.Close();return nil,net.ErrClosed}
 if old:=c.sockets[ep];old!=nil{
  select{case <-old.done:default:conn.Close();return old,nil}
 }
 c.sockets[ep]=s;go s.read();return s,nil
}
func(c *Client)ResetSockets(){
 if c.lab!=nil{c.lab.ResetSockets()}
 c.controller.NetworkChanged()
 c.socketsMu.Lock()
 for _,s:=range c.sockets{s.close()}
 c.sockets=map[string]*dnsSocket{};c.socketEpoch++
 c.socketsMu.Unlock()
 c.networkChanges.Add(1)
}
func(c *Client)physicalDNS(ctx context.Context,query *dns.Msg,ep,network string)(*dns.Msg,error){
 if network=="tcp"{
  conn,e:=c.dialer.DialContext(ctx,"tcp",ep);if e!=nil{return nil,e}
  defer conn.Close()
  stop:=context.AfterFunc(ctx,func(){conn.Close()});defer stop()
  if deadline,ok:=ctx.Deadline();ok{_ = conn.SetDeadline(deadline)}
  d:=&dns.Conn{Conn:conn};q:=query.Copy();q.Id=dns.Id()
  if e=d.WriteMsg(q);e!=nil{return nil,e}
  r,e:=d.ReadMsg();if e!=nil{return nil,e}
  if r.Id!=q.Id{return nil,errV2DNS};return r,nil
 }
 s,e:=c.socket(ctx,ep);if e!=nil{return nil,e}
 p:=pendingDNS{question:query.Question[0].Name,answer:make(chan *dns.Msg,1)}
 s.mu.Lock()
 var id uint16;found:=false
 for range 65536{s.next++;if _,ok:=s.pending[s.next];!ok{id=s.next;found=true;break}}
 if !found{s.mu.Unlock();return nil,errors.New("DNS transaction identifiers exhausted")}
 s.pending[id]=p;s.mu.Unlock()
 defer func(){s.mu.Lock();delete(s.pending,id);s.mu.Unlock()}()
 q:=query.Copy();q.Id=id
 b,e:=q.Pack();if e!=nil{return nil,e}
 s.writeMu.Lock()
 if e=ctx.Err();e==nil{
  if d,ok:=ctx.Deadline();ok{_ = s.conn.SetWriteDeadline(d)}else{_ = s.conn.SetWriteDeadline(time.Time{})}
  _,e=s.conn.Write(b)
 }
 s.writeMu.Unlock()
 if e!=nil{return nil,e}
 select{
 case r:=<-p.answer:return r,nil
 case <-ctx.Done():return nil,ctx.Err()
 case <-s.done:return nil,net.ErrClosed
 }
}
