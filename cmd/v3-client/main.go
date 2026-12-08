package main

import (
	"context"
	"crypto/tls"
	"flag"
	"io"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Septonious/multidns/transport/v3/direct"
)

func main() {
	endpoint := flag.String("endpoint", "", "authorized direct TLS endpoint")
	name := flag.String("server-name", "", "verified certificate hostname")
	cert := flag.String("cert", "", "client certificate PEM")
	key := flag.String("key", "", "client private key PEM")
	ca := flag.String("ca", "", "server CA PEM")
	input := flag.String("input", "", "input file")
	output := flag.String("output", "", "new output file")
	flag.Parse()
	if *input == "" || *output == "" { log.Fatal("input and output files required") }
	in, err := os.Open(*input)
	if err != nil { log.Fatal(err) }
	defer in.Close()
	out, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil { log.Fatal(err) }
	defer out.Close()
	identity, roots, err := direct.LoadCertificates(*cert, *key, *ca)
	if err != nil { log.Fatal(err) }
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	conn, err := direct.Dial(ctx, *endpoint, &tls.Config{
		ServerName: *name, RootCAs: roots, Certificates: []tls.Certificate{identity},
	}, nil)
	if err != nil { log.Fatal(err) }
	defer conn.Close()
	stop := context.AfterFunc(ctx, func(){ _ = conn.Close() })
	defer stop()
	_ = conn.SetDeadline(time.Now().Add(10*time.Minute))
	done := make(chan error, 2)
	go func(){ _, err := io.Copy(conn,in); if err == nil { err = conn.CloseWrite() }; done <- err }()
	go func(){ _, err := io.Copy(out,conn); done <- err }()
	first := <-done
	if first != nil { _ = conn.Close() }
	second := <-done
	if first != nil { log.Fatal(first) }
	if second != nil { log.Fatal(second) }
	if err := out.Sync(); err != nil { log.Fatal(err) }
}
