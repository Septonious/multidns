package mobile

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"testing"
)

// TestPackageSmokeEngine runs the APK's Go engine for the isolated loopback
// harness in scripts/rev4-package-smoke.py. The harness verifies the echo
// and stops the engine when done. No desktop client is needed in the bundle.
func TestPackageSmokeEngine(t *testing.T) {
	path := os.Getenv("MULTIDNS_SMOKE_PROFILE")
	if path == "" {
		t.Skip("requires the isolated package smoke harness")
	}
	profile, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	engine := NewEngine()
	defer engine.Stop()
	if err := engine.Start(string(profile), 1080, nil); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
}
