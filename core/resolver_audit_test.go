package core

import (
 "bytes"
 "encoding/json"
 "fmt"
 "strings"
 "testing"
)
func TestResolverEvidenceClassification(t *testing.T){
 base:=ResolverAuditEvidence{AssetID:"host",Endpoint:"192.0.2.1",Policy:"restricted",PolicyReviewed:true,FixtureValidated:true,OutsideACL:true,AllowedClient:"known_answer",ExternalUDP:"refused",ExternalTCP:"refused"}
 if r:=classifyResolverEvidence(base);r.Status!="verified_restricted"{t.Fatal(r)}
 e:=base;e.ExternalTCP="timeout";if r:=classifyResolverEvidence(e);r.Status!="inconclusive"{t.Fatal(r)}
 e=base;e.ExternalTCP="known_answer";if r:=classifyResolverEvidence(e);r.Status!="remediation_required"{t.Fatal(r)}
 e.OutsideACL=false;if r:=classifyResolverEvidence(e);r.Status!="inconclusive"{t.Fatal(r)}
 e=base;e.AllowedClient="timeout";if r:=classifyResolverEvidence(e);r.Status!="inconclusive"{t.Fatal(r)}
 e=base;e.Policy="public";e.FixtureValidated=false;if r:=classifyResolverEvidence(e);r.Status!="remediation_required"{t.Fatal(r)}
}
func TestResolverEvidenceFleetOffline(t *testing.T){
 var in,out bytes.Buffer
 enc:=json.NewEncoder(&in)
 for i:=0;i<5000;i++{
  if err:=enc.Encode(ResolverAuditEvidence{AssetID:fmt.Sprint(i),Endpoint:fmt.Sprintf("198.18.%d.%d",i/256,i%256),Policy:"restricted",PolicyReviewed:true,FixtureValidated:true,OutsideACL:true,AllowedClient:"known_answer",ExternalUDP:"refused",ExternalTCP:"refused"});err!=nil{t.Fatal(err)}
 }
 s,e:=AuditResolverEvidence("198.18.0.0/16", &in,&out)
 if e!=nil||s.Reviewed!=5000||s.VerifiedRestricted!=5000||strings.Count(out.String(),"\n")!=5000{t.Fatal(s,e)}
}
func TestResolverAuditRejectsInvalidScopeAndRows(t *testing.T){
 row:="{\"asset_id\":\"host\",\"endpoint\":\"192.0.2.1\"}\n"
 for _,tc:=range []struct{scope,rows string}{
 {"",row},{"192.0.2.0/24",strings.ReplaceAll(row,"192.0.2.1","198.51.100.1")},
 {"192.0.2.0/24",row+row},{"192.0.2.0/24",strings.ReplaceAll(row,"host","")},
 {"192.0.2.0/24",strings.TrimSpace(row)+" {}\n"},
 }{if _,e:=AuditResolverEvidence(tc.scope,strings.NewReader(tc.rows),&bytes.Buffer{});e==nil{t.Fatal("accepted invalid evidence")}}
}
