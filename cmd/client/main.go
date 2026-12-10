package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/Septonious/multidns/core"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	path := flag.String("profile", "profile.json", "profile JSON")
	link := flag.String("link", "", "multidns:// import link (overrides -profile)")
	makeLink := flag.Bool("make-link", false, "print a shareable multidns:// link for -profile and exit")
	addr := flag.String("listen", "127.0.0.1:1080", "SOCKS5 listen address")
	diag := flag.Bool("diag", false, "record diagnostics; write an archive on SIGUSR1 and on exit")
	diagOut := flag.String("diag-out", "", "diagnostics archive path (default multidns-diag-<unix>.zip)")
	flag.Parse()
	var p core.Profile
	var e error
	if *link != "" {
		p, e = core.ParseImportLink(*link)
	} else {
		var b []byte
		if b, e = os.ReadFile(*path); e == nil {
			p, e = core.ParseProfile(string(b))
		}
	}
	if e != nil {
		log.Fatal(e)
	}
	if *makeLink {
		s, err := core.BuildImportLink(p)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(s)
		return
	}
	c, e := core.NewClient(p, nil)
	if e != nil {
		log.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	e = c.Probe(ctx)
	cancel()
	if e != nil {
		log.Fatal(e)
	}
	l, e := net.Listen("tcp", *addr)
	if e != nil {
		log.Fatal(e)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { <-ctx.Done(); c.Close() }()
	var rec *core.DiagnosticsRecorder
	if *diag {
		c.SetDiagnostics(true)
		rec = core.NewDiagnosticsRecorder(900)
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					rec.Record(c.StatsJSON())
				}
			}
		}()
		usr1 := make(chan os.Signal, 1)
		signal.Notify(usr1, syscall.SIGUSR1)
		go func() {
			for range usr1 {
				if out, err := writeClientArchive(c, rec, *diagOut); err != nil {
					log.Printf("diagnostics export failed: %v", err)
				} else {
					log.Printf("diagnostics archive written: %s", out)
				}
			}
		}()
	}
	log.Printf("SOCKS5 ready at %s", *addr)
	e = c.ServeSOCKS(l)
	if rec != nil {
		if out, err := writeClientArchive(c, rec, *diagOut); err == nil {
			log.Printf("diagnostics archive written: %s", out)
		}
	}
	if ctx.Err() == nil && e != nil {
		log.Fatal(e)
	}
}

func writeClientArchive(c *core.Client, rec *core.DiagnosticsRecorder, out string) (string, error) {
	if out == "" {
		out = fmt.Sprintf("multidns-diag-%d.zip", time.Now().Unix())
	}
	f, err := os.Create(out)
	if err != nil {
		return "", err
	}
	if err := c.WriteDiagnosticsArchive(f, "linux", "", "cmd/client", rec.Samples()); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return out, nil
}
