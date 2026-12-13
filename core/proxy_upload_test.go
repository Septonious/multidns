package core

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
	"time"

	"github.com/miekg/dns"
)

// Hold actual replies on isolated loopback so cancellation happens while
// payload is outstanding. Each byte must leave the gauge exactly once.
func TestRev4ProxyAccounting(t *testing.T) {
	for _, abort := range []bool{false, true} {
		t.Run(map[bool]string{false: "drain", true: "cancel"}[abort], func(t *testing.T) {
			backend := rev4TestServer(t)
			held := make(chan struct{})
			release := make(chan struct{})
			addr := testDNS(t, dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
				select {
				case <-held:
					<-release
				default:
				}
				backend.ServeDNS(w, m)
			}))
			c := fieldClient(t, addr)
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			if err := c.Probe(ctx); err != nil {
				t.Fatal(err)
			}
			remote, err := c.DialContext(ctx, "tcp", echoTCP(t))
			if err != nil {
				t.Fatal(err)
			}
			defer remote.Close()
			s := remote.(*Conn)
			local, writer := net.Pipe()
			defer local.Close()
			defer writer.Close()
			local.SetDeadline(time.Now().Add(6 * time.Second))
			writer.SetDeadline(time.Now().Add(6 * time.Second))
			s.SetDeadline(time.Now().Add(6 * time.Second))
			close(held)
			unblock := func() {
				select {
				case <-release:
				default:
					close(release)
				}
			}
			defer unblock()
			data := bytes.Repeat([]byte("abcd"), 2048)
			done := make(chan error, 1)
			go func() { _, err := s.copyUpload(local); done <- err }()
			if err := writeFull(writer, data); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			until := time.Now().Add(2 * time.Second)
			for c.Stats().ProxyUploadPending != int64(len(data)) && time.Now().Before(until) {
				time.Sleep(time.Millisecond)
			}
			var view struct {
				Pending  int64  `json:"proxy_upload_pending_bytes"`
				Uploaded uint64 `json:"uploaded"`
			}
			if err := json.Unmarshal([]byte(c.SummaryJSON()), &view); err != nil || view.Pending != int64(len(data)) || view.Uploaded != 0 {
				t.Fatal("incorrect outstanding count", view, err)
			}
			if abort {
				remote.Close()
			} else {
				unblock()
			}
			select {
			case err := <-done:
				if (err != nil) != abort {
					t.Fatal("unexpected proxy exit", err)
				}
			case <-ctx.Done():
				t.Fatal("proxy did not stop")
			}
			unblock()
			if c.Stats().ProxyUploadPending != 0 || c.Stats().ActiveUploads != 0 {
				t.Fatal("pending bytes survived stream termination")
			}
			if abort {
				if c.Stats().Uploaded != 0 {
					t.Fatal("canceled data counted as sent")
				}
				return
			}
			got := make([]byte, len(data))
			if _, err := io.ReadFull(s, got); err != nil || !bytes.Equal(data, got) {
				t.Fatal("echo", err)
			}
			stats := c.Stats()
			if stats.Uploaded != uint64(len(data)) || stats.Downloaded != stats.Uploaded {
				t.Fatal("payload totals", stats.Uploaded, stats.Downloaded)
			}
		})
	}
}
