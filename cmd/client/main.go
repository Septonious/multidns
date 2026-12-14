package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/Septonious/multidns/core"
)

func main() {
	path := flag.String("profile", "profile.json", "profile JSON")
	link := flag.String("link", "", "multidns:// import link (overrides -profile)")
	makeLink := flag.Bool("make-link", false, "print a shareable multidns:// link for -profile and exit")
	addr := flag.String("listen", "127.0.0.1:1080", "SOCKS5 listen address")
	diag := flag.Bool("diag", false, "record diagnostics; write an archive on SIGUSR1 and on exit")
	diagOut := flag.String("diag-out", "", "diagnostics archive path (default multidns-diag-<unix-ns>.zip)")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	c, e := core.NewRev4Client(ctx, p, nil)
	if e != nil {
		log.Fatal(e)
	}
	defer c.Close()
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	e = c.Probe(probe)
	cancel()
	if e != nil {
		log.Fatal(e)
	}
	l, e := net.Listen("tcp", *addr)
	if e != nil {
		log.Fatal(e)
	}
	var rec *core.DiagnosticsRecorder
	if *diag {
		c.SetDiagnostics(true)
		rec = core.NewDiagnosticsRecorder(core.DiagnosticsHistory)
		go rec.Run(ctx, c)
		usr1 := make(chan os.Signal, 1)
		signal.Notify(usr1, syscall.SIGUSR1)
		defer signal.Stop(usr1)
		go func() {
			for {
				select {
				case <-ctx.Done():
					return
				case <-usr1:
				}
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
		if out, err := writeClientArchive(c, rec, *diagOut); err != nil {
			log.Printf("diagnostics export failed: %v", err)
		} else {
			log.Printf("diagnostics archive written: %s", out)
		}
	}
	if ctx.Err() == nil && e != nil {
		log.Fatal(e)
	}
}

func writeClientArchive(c *core.Client, rec *core.DiagnosticsRecorder, out string) (string, error) {
	if out == "" {
		out = fmt.Sprintf("multidns-diag-%d.zip", time.Now().UnixNano())
	}
	// A failed export must leave the previous complete snapshot intact.
	f, err := os.CreateTemp(filepath.Dir(out), ".multidns-diag-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	if err := c.WriteDiagnosticsArchive(f, "linux", "", "cmd/client", rec.ExportSamples(c)); err != nil {
		f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(f.Name(), out); err != nil {
		return "", err
	}
	return out, nil
}
