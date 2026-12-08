package main

import (
	"context"
	"fmt"
	"flag"
	"github.com/Septonious/multidns/core"
	"github.com/miekg/dns"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	addr := flag.String("listen", ":53", "DNS listen address")
	domain := flag.String("domain", "", "delegated tunnel domain")
	usersFile := flag.String("users-file", "", "Rev3 user credential JSON file")
	version := flag.Bool("version", false, "show application version")
	flag.Parse()
	if *domain==core.RC9LabDomain{h,_,err:=net.SplitHostPort(*addr);if err!=nil||net.ParseIP(h)==nil||!net.ParseIP(h).IsLoopback(){log.Fatal("RC9 lab requires literal loopback listen address")}}
	if *version { fmt.Println(core.TransportVersion);return }
	var s *core.Server
	var e error
	usersJSON:=os.Getenv("MULTIDNS_USERS_JSON")
	if *usersFile!=""{
	 if usersJSON!=""{log.Fatal("configure one Rev3 user source")}
	 b,err:=os.ReadFile(*usersFile);if err!=nil{log.Fatal(err)};usersJSON=string(b)
	}
	revision:="v2"
	if usersJSON!=""{
	 if os.Getenv("MULTIDNS_KEY")!=""{log.Fatal("remove legacy MULTIDNS_KEY when configuring Rev3 users")}
	 s,e=core.NewServerWithUsers(*domain,usersJSON);revision="v3"
	}else{
	 s,e=core.NewServer(*domain,os.Getenv("MULTIDNS_KEY"))
	}
	if e != nil {
		log.Fatal(e)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go s.Cleanup(ctx)
	packet, e := net.ListenPacket("udp", *addr)
	if e != nil {
		log.Fatal(e)
	}
	if socket, ok := packet.(*net.UDPConn); ok {
		_ = socket.SetReadBuffer(1 << 20)
		_ = socket.SetWriteBuffer(1 << 20)
	}
	udp := &dns.Server{PacketConn: packet, Handler: s, UDPSize: 4096}
	tcp := &dns.Server{Addr: *addr, Net: "tcp", Handler: s, MaxTCPQueries: -1,
		IdleTimeout: func() time.Duration { return 30 * time.Second }}
	go func() { <-ctx.Done(); udp.Shutdown(); tcp.Shutdown() }()
	go func() {
		if e := tcp.ListenAndServe(); e != nil {
			log.Print(e)
			cancel()
		}
	}()
	log.Printf("MultiDNS protocol %s authoritative server on %s for %s", revision,*addr,*domain)
	if e := udp.ActivateAndServe(); e != nil {
		log.Fatal(e)
	}
}
