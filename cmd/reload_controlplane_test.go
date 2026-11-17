package cmd

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dymmer-code/dymploy/internal/config"
	"github.com/dymmer-code/dymploy/internal/deploy"
	"github.com/dymmer-code/dymploy/internal/deploy/s3store"
	"github.com/dymmer-code/dymploy/internal/deploy/sshremote"
)

// controlPlaneConfig is a configuration that talks to a control plane, with the given targets in a drop-in.
func controlPlaneConfig(t *testing.T, dir, targets string) string {
	t.Helper()
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte(strings.Repeat("x", 43)), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := hookConfig(t, dir, freeAddr(t), "control_plane:\n  url: wss://dymmer.test/builders/websocket\n  builder_id: b-1\n  token_file: "+token+"\n")
	if targets != "" {
		dropIn(t, cfg, "30-targets.yaml", targets)
	}
	return cfg
}

func newTestReloader(t *testing.T, path string) (*reloader, *configInForce, *atomic.Int32) {
	t.Helper()
	cur, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	remote, store, targets := deploy.Remote(&sshremote.Remote{}), deploy.Store(&s3store.Store{}), deploy.NewTargets()
	if err := applyTargets(cur, remote, store, targets); err != nil {
		t.Fatal(err)
	}
	inForce, told := newConfigInForce(cur), &atomic.Int32{}
	return &reloader{path: path, cur: cur, remote: remote, store: store, targets: targets, inForce: inForce,
		changed: func() { told.Add(1) }, log: slog.New(slog.NewTextHandler(io.Discard, nil))}, inForce, told
}

// With a control plane the targets used to need a restart; now they are applied, and what decides with the configuration
// while running (the check of an application, the inventory) sees the revision in force.
func TestReloadAppliesTargetsWithAControlPlane(t *testing.T) {
	dir := tmpDir(t)
	cfg := controlPlaneConfig(t, dir, "")
	rl, inForce, told := newTestReloader(t, cfg)
	if len(inForce.Get().Targets) != 0 {
		t.Fatal("no targets at the start")
	}
	dropIn(t, cfg, "30-targets.yaml", targetFiles(t, dir, "production"))
	msg, err := rl.Reload()
	if err != nil || !strings.Contains(msg, "1 targets") {
		t.Fatalf("msg=%q err=%v", msg, err)
	}
	if _, ok := inForce.Get().Targets["production"]; !ok {
		t.Fatal("the configuration in force must have the new target")
	}
	if _, ok := rl.targets.Get("production"); !ok {
		t.Fatal("the deployer must have the new target")
	}
	if told.Load() != 1 {
		t.Fatalf("whoever follows the catalogue must be told once, was %d", told.Load())
	}

	// A target that cannot work changes nothing, in either place, and nobody is told.
	os.Remove(filepath.Join(dir, "production.key"))
	if _, err := rl.Reload(); err == nil || !strings.Contains(err.Error(), "previous targets stay in force") {
		t.Fatalf("%v", err)
	}
	if _, ok := inForce.Get().Targets["production"]; !ok {
		t.Fatal("a refused reload must keep the configuration in force")
	}
	if told.Load() != 1 {
		t.Fatalf("a refused reload must not tell anybody, was %d", told.Load())
	}

	// And a target that goes away is gone from both.
	if err := os.Remove(filepath.Join(filepath.Dir(cfg), config.DropInDir, "30-targets.yaml")); err != nil {
		t.Fatal(err)
	}
	if _, err := rl.Reload(); err != nil {
		t.Fatal(err)
	}
	if len(inForce.Get().Targets) != 0 {
		t.Fatal("the removed target must leave the configuration in force")
	}
	if _, ok := rl.targets.Get("production"); ok {
		t.Fatal("the removed target must leave the deployer")
	}
	if told.Load() != 2 {
		t.Fatalf("told %d", told.Load())
	}
}

// What is local trust (the control plane section) still needs a restart: only the targets and the policy move.
func TestReloadStillRefusesChangesToTheControlPlane(t *testing.T) {
	dir := tmpDir(t)
	cfg := controlPlaneConfig(t, dir, "")
	rl, inForce, told := newTestReloader(t, cfg)
	dropIn(t, cfg, "40-more.yaml", "control_plane:\n  builder_id: other\n")
	_, err := rl.Reload()
	if err == nil {
		t.Fatal("a second place that sets the control plane is an error")
	}
	// Edit the main file instead.
	b, _ := os.ReadFile(cfg)
	if err := os.Remove(filepath.Join(filepath.Dir(cfg), config.DropInDir, "40-more.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, []byte(strings.Replace(string(b), "builder_id: b-1", "builder_id: other", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rl.Reload(); err == nil || !strings.Contains(err.Error(), "control_plane") {
		t.Fatalf("%v", err)
	}
	if inForce.Get().ControlPlane.BuilderID != "b-1" || told.Load() != 0 {
		t.Fatal("a refused reload changes and tells nothing")
	}
}

// Reloads while jobs are asking for targets and the control plane is checking applications: run with -race. A reader
// sees a configuration and a target set that are each whole, never half of one revision.
func TestReloadWhileTheTargetsAreBeingUsed(t *testing.T) {
	dir := tmpDir(t)
	cfg := controlPlaneConfig(t, dir, targetFiles(t, dir, "production"))
	rl, inForce, _ := newTestReloader(t, cfg)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			c := inForce.Get()
			if _, ok := c.Targets["production"]; !ok {
				t.Error("a revision without the target was seen")
				return
			}
			if _, ok := rl.targets.Get("production"); !ok {
				t.Error("the deployer lost the target during a reload")
				return
			}
		}
	}()
	for i := 0; i < 30; i++ {
		if _, err := rl.Reload(); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	<-done
}
