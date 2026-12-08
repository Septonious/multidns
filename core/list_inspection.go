package core

import (
 "strings"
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
  ep,e:=Endpoint(s)
  if e!=nil{out.Invalid++;continue}
  if _,ok:=seen[ep];ok{out.Duplicates++;continue}
  seen[ep]=struct{}{}
  out.Unique++
 }
 return out
}
