package main

import (
	"context"
	"crypto/tls"
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Septonious/multidns/transport/v3/direct"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8443", "direct TLS listen address")
	target := flag.String("service", "", "fixed loopback TCP application service")
	cert := flag.String("cert", "", "server certificate PEM")
	key := flag.String("key", "", "server private key PEM")
	ca := flag.String("client-ca", "", "trusted client CA PEM")
	limit := flag.Int("max-connections", 32, "concurrent connections, including handshakes")
	idle := flag.Duration("idle-timeout", direct.DefaultIdleTimeout, "maximum time without successful writes in either direction")
	flag.Parse()
	if *idle <= 0 { log.Fatal("idle-timeout must be positive") }
	host, _, err := net.SplitHostPort(*target)
	if err != nil || net.ParseIP(host) == nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("service must be a fixed literal loopback host:port")
	}
	identity, roots, err := direct.LoadCertificates(*cert, *key, *ca)
	if err != nil { log.Fatal(err) }
	var server *direct.Server
	server, err = direct.NewServer(&tls.Config{
		Certificates: []tls.Certificate{identity},
		ClientCAs: roots, ClientAuth: tls.RequireAndVerifyClientCert,
	}, *limit, func(ctx context.Context, conn *tls.Conn) error {
		return server.BridgeFixedWithIdleTimeout(ctx, conn, *target, *idle)
	})
	if err != nil { log.Fatal(err) }
	l, err := net.Listen("tcp", *listen)
	if err != nil { log.Fatal(err) }
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go func() {
		ticker := time.NewTicker(30*time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done(): return
			case <-ticker.C: log.Printf("direct health: %+v", server.Snapshot())
			}
		}
	}()
	log.Printf("MultiDNS direct %s at %s", direct.Version, l.Addr())
	if err := server.Serve(ctx, l); err != nil { log.Fatal(err) }
}
