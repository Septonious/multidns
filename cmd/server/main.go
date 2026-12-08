package main

import (
	"context"
	"flag"
	"fmt"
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
	usersFile := flag.String("users-file", "", "Rev4 user registry JSON file")
	legacy := flag.Bool("legacy-v1", false, "explicit historical V1 control mode")
	version := flag.Bool("version", false, "print server version")
	flag.Parse()
	if *version {
		fmt.Println(core.TransportVersion)
		return
	}
	users := os.Getenv("MULTIDNS_USERS_JSON")
	if *usersFile != "" {
		if users != "" {
			log.Fatal("configure exactly one Rev4 registry source")
		}
		b, err := os.ReadFile(*usersFile)
		if err != nil {
			log.Fatal(err)
		}
		users = string(b)
	}
	var s *core.Server
	var e error
	revision := "v4"
	if *legacy {
		if users != "" {
			log.Fatal("legacy mode cannot use a Rev4 registry")
		}
		s, e = core.NewServer(*domain, os.Getenv("MULTIDNS_KEY"))
		revision = "v1 (explicit control)"
	} else {
		if os.Getenv("MULTIDNS_KEY") != "" {
			log.Fatal("remove legacy MULTIDNS_KEY before using Rev4")
		}
		s, e = core.NewServerWithUsers(*domain, users)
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
	defer packet.Close()
	listener, e := net.Listen("tcp", *addr)
	if e != nil {
		log.Fatal(e)
	}
	defer listener.Close()
	udp := &dns.Server{PacketConn: packet, Handler: s, UDPSize: 4096}
	tcp := &dns.Server{Listener: listener, Handler: s, MaxTCPQueries: -1,
		IdleTimeout: func() time.Duration { return 30 * time.Second }}
	go func() { <-ctx.Done(); udp.Shutdown(); tcp.Shutdown() }()
	go func() {
		if e := tcp.ActivateAndServe(); e != nil {
			log.Print(e)
			cancel()
		}
	}()
	log.Printf("MultiDNS protocol %s authoritative server on %s for %s", revision, *addr, *domain)
	if e := udp.ActivateAndServe(); e != nil {
		log.Fatal(e)
	}
}
