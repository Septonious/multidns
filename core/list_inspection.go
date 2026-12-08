package core

import (
 "strings"
 "net"
 "net/netip"
)

// EndpointListSummary is an offline inventory operation. It makes no
// queries and does not change the live scan limits.
type EndpointListSummary struct{
 Entries int `json:"entries"`
 Unique int `json:"unique"`
 Duplicates int `json:"duplicates"`
 Invalid int `json:"invalid"`
}
func InspectEndpointList(input string)EndpointListSummary{
 var out EndpointListSummary
 seen:=map[string]struct{}{}
 for _,s:=range strings.FieldsFunc(input,func(r rune)bool{return r==' '||r=='\t'||r=='\r'||r=='\n'||r==','}){
  out.Entries++
  ep,e:=canonicalInventoryEndpoint(s)
  if e!=nil{out.Invalid++;continue}
  if _,ok:=seen[ep];ok{out.Duplicates++;continue}
  seen[ep]=struct{}{}
  out.Unique++
 }
 return out
}

func canonicalInventoryEndpoint(s string)(string,error){
 ep,e:=Endpoint(s);if e!=nil{return "",e}
 host,port,e:=net.SplitHostPort(ep);if e!=nil{return "",e}
 addr,e:=netip.ParseAddr(host);if e!=nil{return "",e}
 return net.JoinHostPort(addr.Unmap().String(),port),nil
}
