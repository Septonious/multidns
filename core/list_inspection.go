package core

import (
 "strings"
 "net"
 "net/netip"
 "math/big"
)

// EndpointListSummary is an offline inventory operation. It makes no
// queries and does not change the live scan limits.
type EndpointListSummary struct{
 Entries int `json:"entries"`
 Unique int `json:"unique"`
 Duplicates int `json:"duplicates"`
 Invalid int `json:"invalid"`
 UniqueAddresses string `json:"unique_addresses"`
 OverlappingAddresses string `json:"overlapping_addresses"`
}
func InspectEndpointList(input string)EndpointListSummary{
 var out EndpointListSummary
 var tokens []string
 total:=new(big.Int)
 seen:=map[string]struct{}{}
 for _,raw:=range inventoryTokens(input){
  out.Entries++
  token,e:=normalizedInventoryToken(raw)
  if e!=nil{out.Invalid++;continue}
  ranges,e:=parseRanges(token)
  if e!=nil{out.Invalid++;continue}
  for _,r:=range ranges{total.Add(total,addressCount(r))}
  tokens=append(tokens,token)
  if _,ok:=seen[token];ok{out.Duplicates++;continue}
  seen[token]=struct{}{}
  out.Unique++
 }
 distinct:=new(big.Int)
 if len(tokens)>0{
  ranges,e:=parseRanges(strings.Join(tokens,"\n"))
  if e==nil{for _,r:=range ranges{distinct.Add(distinct,addressCount(r))}}
 }
 out.UniqueAddresses=distinct.String()
 out.OverlappingAddresses=new(big.Int).Sub(total,distinct).String()
 return out
}

func canonicalInventoryEndpoint(s string)(string,error){
 ep,e:=Endpoint(s);if e!=nil{return "",e}
 host,port,e:=net.SplitHostPort(ep);if e!=nil{return "",e}
 addr,e:=netip.ParseAddr(host);if e!=nil{return "",e}
 return net.JoinHostPort(addr.Unmap().String(),port),nil
}
