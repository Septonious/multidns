package core

import (
 "encoding/json"
 "fmt"
 "io"
 "strings"
 "time"

 "github.com/Septonious/multidns/transport/v2/session"
 "github.com/Septonious/multidns/transport/v3/identity"
 "github.com/miekg/dns"
)

// NewServerWithUsers is intentionally exclusive: a Rev3 user registry never
// accepts a legacy hello or a v2 data packet.
func NewServerWithUsers(domain,usersJSON string)(*Server,error){
 if len(usersJSON)>8192{return nil,fmt.Errorf("invalid Rev3 user registry")}
 decoder:=json.NewDecoder(strings.NewReader(usersJSON))
 token,e:=decoder.Token();if e!=nil||token!=json.Delim('{'){return nil,fmt.Errorf("expected a Rev3 user object")}
 users:=map[identity.UserID]identity.Credential{}
 keys:=map[identity.Credential]bool{}
 normalized:=""
 for decoder.More(){
  token,e=decoder.Token();if e!=nil{return nil,fmt.Errorf("invalid user ID")}
  name,ok:=token.(string);if !ok{return nil,fmt.Errorf("invalid user ID")}
  var text string;if e=decoder.Decode(&text);e!=nil{return nil,fmt.Errorf("invalid user credential")}
  u,e:=identity.ParseUserID(name);if e!=nil{return nil,e}
  key,e:=identity.ParseCredential(text);if e!=nil{return nil,e}
  if _,exists:=users[u];exists||keys[key]||len(users)>=identity.MaxUsers{return nil,fmt.Errorf("duplicate user or credential, or user limit exceeded")}
  p:=Profile{Domain:domain,Key:text,ClientID:name,ProtocolVersion:3,Groups:[]Group{{Resolvers:[]string{"127.0.0.1"}}}}
  if e=p.Validate();e!=nil{return nil,e};normalized=p.Domain
  users[u]=key;keys[key]=true
 }
 token,e=decoder.Token();if e!=nil||token!=json.Delim('}')||len(users)==0{return nil,fmt.Errorf("invalid or empty Rev3 user registry")}
 if _,e=decoder.Token();e!=io.EOF{return nil,fmt.Errorf("trailing data in Rev3 user registry")}
 s:=newV2Server(normalized,"");s.users=users
 return &Server{Domain:normalized,v2:s},nil
}

func (s *v2Server)rev3Key(packet []byte)(identity.Credential,error){
 if len(packet)!=session.HelloV3Size{return identity.Credential{},session.ErrHandshake}
 id,e:=identity.ParseHeader(packet[:identity.HeaderSize]);if e!=nil{return identity.Credential{},session.ErrHandshake}
 key,ok:=s.users[id.User];if !ok{return identity.Credential{},session.ErrHandshake};return key,nil
}

func (s *v2Server)helloV3(packet []byte,now time.Time)([]byte,error){
 key,e:=s.rev3Key(packet);if e!=nil{return nil,e}
 h,e:=session.ParseHelloV3(key,s.domain,packet,now,false);if e!=nil{return nil,e}
 return s.acceptHello(packet,now,h.Nonce,h.Identity,h.Receive,func(slot uint16)([]byte,session.Keys,error){return session.NewWelcomeV3(key,s.domain,h,slot)})
}
func(s *v2Server)diagnosticV3(packet []byte,now time.Time)([]byte,error){
 key,e:=s.rev3Key(packet);if e!=nil{return nil,e};return session.DiagnosticReplyV3(key,s.domain,packet,now)
}

func clientHello(p Profile,now time.Time)(string,[]byte,func([]byte)(session.Keys,error),error){
 if p.ProtocolVersion==3{
  u,e:=identity.ParseUserID(p.ClientID);if e!=nil{return "",nil,nil,e}
  key,e:=identity.ParseCredential(p.Key);if e!=nil{return "",nil,nil,e}
  h,e:=session.NewHelloV3(key,u,p.Domain,session.MaxReceive,now,false);if e!=nil{return "",nil,nil,e}
  return v3HelloLabel,h.Packet[:],func(b []byte)(session.Keys,error){return session.AcceptWelcomeV3(key,p.Domain,h,b)},nil
 }
 h,e:=session.NewHello(p.Key,p.Domain,session.MaxReceive,now);if e!=nil{return "",nil,nil,e}
 return v2HelloLabel,h.Packet[:],func(b []byte)(session.Keys,error){return session.AcceptWelcome(p.Key,p.Domain,h,b)},nil
}

func diagnosticQuery(p Profile,mtu int,now time.Time)(*dns.Msg,func([]byte)bool,error){
 if p.ProtocolVersion==3{
  u,e:=identity.ParseUserID(p.ClientID);if e!=nil{return nil,nil,e}
  key,e:=identity.ParseCredential(p.Key);if e!=nil{return nil,nil,e}
  h,e:=session.NewHelloV3(key,u,p.Domain,session.MinReceive,now,true);if e!=nil{return nil,nil,e}
  q,e:=v2Query(v3DiagnosticLabel,h.Packet[:],p.Domain,mtu)
  return q,func(b []byte)bool{return session.VerifyDiagnosticV3(key,p.Domain,h,b)},e
 }
 h,e:=session.DiagnosticRequest(p.Key,p.Domain,now);if e!=nil{return nil,nil,e}
 q,e:=v2Query(v2DiagnosticLabel,h.Packet[:],p.Domain,mtu)
 return q,func(b []byte)bool{return session.VerifyDiagnostic(p.Key,p.Domain,h,b)},e
}

// Each request binding carries its sequence number in its own authenticated
// session context. The caller has already checked the packet size.
func packetBinding(packet []byte,rev3 bool)[]byte{
 if rev3{return packet[identity.HeaderSize:identity.HeaderSize+4]}
 return packet[2:6]
}
