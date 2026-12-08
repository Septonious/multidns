package core

import (
 "fmt"
 "math/big"
 "net/netip"
 "strings"
)

// Inventory mode performs ordinary DNS NS/A health checks only. Detailed
// carrier diagnostics are independently validated as explicit endpoints.
const maxInventoryAddresses = 1048576

func isNSInventory(o ScanOptions) bool {
 return len(o.Checks)==1 && o.Checks[0]=="NS"
}

func inventoryTokens(input string) []string {
 return strings.FieldsFunc(input,func(r rune)bool{
  return r==' '||r=='\t'||r=='\r'||r=='\n'||r==','
 })
}

// Inventory ranges are counted without expanding an address list. Reject
// IPv4-mapped prefixes: their mask lengths are ambiguous after unmapping.
func normalizedInventoryToken(raw string)(string,error){
 if p,e:=netip.ParsePrefix(raw);e==nil{
  if p.Addr().Is4In6(){return "",fmt.Errorf("use native IPv4 CIDR instead of a mapped prefix")}
  return p.Masked().String(),nil
 }
 ep,e:=canonicalInventoryEndpoint(raw)
 if e!=nil{return "",e}
 return ep,nil
}

func addressCount(r interval)*big.Int{
 low:=new(big.Int).SetBytes(r.lo.AsSlice())
 high:=new(big.Int).SetBytes(r.hi.AsSlice())
 return high.Sub(high,low).Add(high,big.NewInt(1))
}

func inventoryScanRanges(input string)([]interval,error){
 var tokens []string
 for _,raw:=range inventoryTokens(input){
  token,e:=normalizedInventoryToken(raw);if e!=nil{return nil,e}
  tokens=append(tokens,token)
 }
 ranges,e:=parseRanges(strings.Join(tokens,"\n"));if e!=nil{return nil,e}
 total:=new(big.Int)
 for _,r:=range ranges{total.Add(total,addressCount(r))}
 if total.Cmp(big.NewInt(maxInventoryAddresses))>0{
  return nil,fmt.Errorf("NS inventory supports up to %d distinct addresses per scan; got %s",maxInventoryAddresses,total.String())
 }
 return ranges,nil
}
