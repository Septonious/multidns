package main

import (
	"context"
	"encoding/json"
	"flag"
	"github.com/Septonious/multidns/core"
	"log"
	"os"
	"os/signal"
	"sync"
	"strings"
	"syscall"
)

func main() {
	path := flag.String("profile", "profile.json", "server profile")
 auditEvidence:=flag.String("audit-evidence","","offline administrative evidence JSONL file")
 auditScope:=flag.String("audit-scope","","managed CIDR scope file for offline audit")
	ranges := flag.String("ranges", "", "authorized IP endpoints; CIDR prefixes in NS-only inventory mode")
	workers := flag.Int("workers", 4, "concurrent endpoints, 1..4")
	timeout := flag.Int("timeout", 1500, "timeout milliseconds")
	checks := flag.String("checks", "", "optional comma-separated NS,TXT,RND,DPI,EDNS,NXD,E2E diagnostics (NS alone enables CIDR inventory; other checks use explicit IPs; workers <= 4)")
	nsZone := flag.String("ns-zone","","operator-controlled zone for NS health checks")
 diagnosticZone := flag.String("diagnostic-zone", "", "operator-controlled fixture DNS zone")
	flag.Parse()
 if *auditEvidence!=""||*auditScope!=""{
  if *auditEvidence==""||*auditScope==""{log.Fatal("audit requires both -audit-evidence and -audit-scope")}
  scope,e:=os.ReadFile(*auditScope);if e!=nil{log.Fatal(e)}
  f,e:=os.Open(*auditEvidence);if e!=nil{log.Fatal(e)};defer f.Close()
  summary,e:=core.AuditResolverEvidence(string(scope),f,os.Stdout)
  if e!=nil{log.Fatal(e)}
  b,_:=json.Marshal(summary);log.Print(string(b))
  return
 }
 b, e := os.ReadFile(*path)
	if e != nil {
		log.Fatal(e)
	}
	p, e := core.ParseProfile(string(b))
	if e != nil {
		log.Fatal(e)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	var mu sync.Mutex
	encoder := json.NewEncoder(os.Stdout)
	var selected []string
	if *checks!="" { for _,name:=range strings.Split(*checks,","){selected=append(selected,strings.ToUpper(strings.TrimSpace(name)))} }
	e = core.Scan(ctx, core.ScanOptions{Ranges: *ranges, Workers: *workers, TimeoutMS: *timeout, Profile: p, Checks:selected, DiagnosticZone:*diagnosticZone, NSZone:*nsZone}, nil, func(r core.ScanResult) { mu.Lock(); defer mu.Unlock(); encoder.Encode(r) })
	if e != nil && ctx.Err() == nil {
		log.Fatal(e)
	}
}
