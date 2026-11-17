package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// syncConfig is a configuration with a source that prints the file `answer`, and the key files the targets will use.
func syncConfig(t *testing.T, dir string) (cfg, answer string) {
	t.Helper()
	targetFiles(t, dir, "ssh") // writes ssh.key and ssh.known_hosts
	answer = filepath.Join(dir, "answer.json")
	extra := "config_sources:\n  platform:\n    command: [/bin/cat, " + answer + "]\n    namespace: ns-1\n" +
		"catalog:\n  owners: [owner-1]\n  allowed_hosts: [10.0.0.7]\n  ssh_keys: {k1: " + dir + "/ssh.key}\n  known_hosts: {h1: " + dir + "/ssh.known_hosts}\n"
	return hookConfig(t, dir, freeAddr(t), extra), answer
}

func say(t *testing.T, answer, repo string) {
	t.Helper()
	apps := `[{"id":"a1","owner_id":"owner-1","repository":{"provider":"github","owner":"acme","name":"` + repo + `","branches":["main"],"installation_ids":[]},` +
		`"targets":[{"name":"production","host":"10.0.0.7","port":22,"user":"deploy","upload_dir":"dymploy-uploads","ssh_key_ref":"k1","known_hosts_ref":"h1"}]}]`
	sum := sha256.Sum256([]byte(apps))
	doc := `{"schema_version":1,"namespace":"ns-1","status":"ok","revision":"` + hex.EncodeToString(sum[:]) + `","applications":` + apps + `}`
	if err := os.WriteFile(answer, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestSyncWithoutADaemonWritesTheDropInAndReportsIt(t *testing.T) {
	dir := tmpDir(t)
	cfg, answer := syncConfig(t, dir)
	say(t, answer, "blog")
	out, _, err := run(t, context.Background(), "sync", "--config", cfg, "--dry-run")
	if err != nil || !strings.Contains(out, "would apply") || !strings.Contains(out, "+production") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.d", "50-source-platform.yaml")); err == nil {
		t.Fatal("a dry run writes nothing")
	}
	out, _, err = run(t, context.Background(), "sync", "--config", cfg)
	if err != nil || !strings.Contains(out, "applied") || !strings.Contains(out, "daemon is not running") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, _, err = run(t, context.Background(), "sync", "--config", cfg)
	if err != nil || !strings.Contains(out, "up to date") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, _, err = run(t, context.Background(), "sync", "--config", cfg, "--status")
	if err != nil || !strings.Contains(out, "platform: revision") || strings.Contains(out, "failing") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if _, _, err = run(t, context.Background(), "sync", "--config", cfg, "nope"); err == nil {
		t.Fatal("an unknown source is an error")
	}
}

func TestSyncStatusFailsWhileASourceFails(t *testing.T) {
	dir := tmpDir(t)
	cfg, answer := syncConfig(t, dir)
	say(t, answer, "blog")
	if _, _, err := run(t, context.Background(), "sync", "--config", cfg); err != nil {
		t.Fatal(err)
	}
	good, _ := os.ReadFile(filepath.Join(dir, "config.d", "50-source-platform.yaml"))
	if err := os.WriteFile(answer, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, context.Background(), "sync", "--config", cfg)
	if err == nil || !strings.Contains(err.Error(), "last good configuration stays") || !strings.Contains(out, "platform:") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	out, _, err = run(t, context.Background(), "sync", "--config", cfg, "--status")
	if err == nil || !strings.Contains(out, "failing since") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, "config.d", "50-source-platform.yaml")); string(now) != string(good) {
		t.Fatal("the last good file must stay")
	}
}

// With a daemon running, the sync has it load the new policy: a repository the source brings can then be built.
func TestSyncMakesTheRunningDaemonLoadWhatTheSourceSays(t *testing.T) {
	dir := tmpDir(t)
	cfg, answer := syncConfig(t, dir)
	addr := ""
	for _, l := range strings.Split(mustRead(t, cfg), "\n") {
		if strings.HasPrefix(l, "listen: ") {
			addr = strings.TrimPrefix(l, "listen: ")
		}
	}
	stop := startWith(t, cfg, filepath.Join(dir, "c.sock"))
	defer stop()
	if r := signedPush(t, addr, "s-1", "blog", "refs/heads/main", hookSecret); r.StatusCode != 403 {
		t.Fatalf("before the sync: %d", r.StatusCode)
	}
	say(t, answer, "blog")
	out, _, err := run(t, context.Background(), "sync", "--config", cfg)
	if err != nil || !strings.Contains(out, "applied") || strings.Contains(out, "not running") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if r := signedPush(t, addr, "s-2", "blog", "refs/heads/main", hookSecret); r.StatusCode == 403 {
		t.Fatalf("after the sync the repository of the source must be allowed: %d", r.StatusCode)
	}
	// And when the source stops saying it, the repository is no longer allowed.
	say(t, answer, "other")
	if _, _, err := run(t, context.Background(), "sync", "--config", cfg); err != nil {
		t.Fatal(err)
	}
	if r := signedPush(t, addr, "s-3", "blog", "refs/heads/main", hookSecret); r.StatusCode != 403 {
		t.Fatalf("after the source dropped it: %d", r.StatusCode)
	}
}

func mustRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The daemon asks its sources by itself, without anybody running `dymploy sync`.
func TestTheDaemonAsksItsSourcesByItself(t *testing.T) {
	old := syncFirstWait.Swap(int64(10 * time.Millisecond))
	defer syncFirstWait.Store(old)
	dir := tmpDir(t)
	cfg, answer := syncConfig(t, dir)
	say(t, answer, "blog")
	stop := startWith(t, cfg, filepath.Join(dir, "c.sock"))
	defer stop()
	file := filepath.Join(dir, "config.d", "50-source-platform.yaml")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(file); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the daemon never asked its source")
		}
		time.Sleep(20 * time.Millisecond)
	}
	out, _, err := run(t, context.Background(), "sync", "--config", cfg, "--status")
	if err != nil || !strings.Contains(out, "platform: revision") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}
