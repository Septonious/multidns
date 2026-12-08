package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Septonious/multidns/transport/v3/direct"
)

func loadUsers(path string) (map[direct.UserID]direct.Key, error) {
	f, err := os.Open(path)
	if err != nil { return nil, errors.New("cannot open private user credential file") }
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 4096 {
		return nil, errors.New("credential file must be a private regular file (0600 or stricter), at most 4096 bytes")
	}
	var entries map[string]string
	d := json.NewDecoder(io.LimitReader(f, 4097))
	if err := d.Decode(&entries); err != nil { return nil, errors.New("invalid user credential JSON") }
	if err := d.Decode(new(any)); err != io.EOF { return nil, errors.New("unexpected trailing credential file content") }
	users := make(map[direct.UserID]direct.Key, len(entries))
	for id, value := range entries {
		uid, err := direct.ParseUserID(id)
		if err != nil { return nil, err }
		key, err := direct.ParseKey(value)
		if err != nil { return nil, err }
		users[uid] = key
	}
	return users, nil
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8443", "UDP listen endpoint")
	service := flag.String("service", "", "fixed literal loopback UDP service")
	allow := flag.String("allow", "127.0.0.0/8,::1/128", "comma-separated permitted source CIDRs")
	keys := flag.String("users", "", "private JSON file mapping user IDs to hex credentials")
	limit := flag.Int("max-peers", 32, "maximum simultaneous associations")
	payload := flag.Int("max-payload", direct.DefaultPayloadSize, "application datagram limit")
	idle := flag.Duration("idle-timeout", direct.DefaultIdleTimeout, "association inactivity limit")
	flag.Parse()
	target, err := netip.ParseAddrPort(*service)
	if err != nil { log.Fatal("invalid fixed service endpoint") }
	var prefixes []netip.Prefix
	for _, v := range strings.Split(*allow, ",") {
		p, err := netip.ParsePrefix(strings.TrimSpace(v))
		if err != nil { log.Fatal("invalid source CIDR") }
		prefixes = append(prefixes, p.Masked())
	}
	users, err := loadUsers(*keys)
	if err != nil { log.Fatal(err) }
	s, err := direct.NewServer(direct.Config{Target:target, Allowed:prefixes, Users:users, MaxPeers:*limit, MaxPayload:*payload, IdleTimeout:*idle})
	if err != nil { log.Fatal(err) }
	addr, err := netip.ParseAddrPort(*listen)
	if err != nil { log.Fatal("invalid listen endpoint") }
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	// A process restart discards replay history. Quarantine before accepting
	// packets so previously accepted timestamps expire on synchronized clocks.
	// This is not a substitute for persistent replay state if clocks roll back.
	log.Print("UDP startup replay quarantine: 31 seconds")
	timer := time.NewTimer(31*time.Second)
	defer timer.Stop()
	select { case <-ctx.Done(): return; case <-timer.C: }
	conn, err := net.ListenUDP("udp", net.UDPAddrFromAddrPort(addr))
	if err != nil { log.Fatal(err) }
	go func() {
		t := time.NewTicker(30*time.Second); defer t.Stop()
		for { select {
		case <-ctx.Done(): return
		case <-t.C: b,_:=json.Marshal(s.Snapshot()); log.Print(string(b))
		} }
	}()
	fmt.Printf("MultiDNS direct UDP %s ready\n", direct.Version)
	if err := s.Serve(ctx, conn); err != nil { log.Fatal(err) }
	b,_:=json.Marshal(s.Snapshot()); fmt.Println(string(b))
}
