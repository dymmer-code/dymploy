package configsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dymmer-code/dymploy/internal/config"
)

type env struct {
	t       *testing.T
	dir     string
	cfg     string // the main configuration file
	answer  string // the file the command source prints
	sync    *Syncer
	reloads int
}

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// newEnv is a server whose source is a command that prints the file `answer`.
func newEnv(t *testing.T, local string) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{t: t, dir: dir, cfg: filepath.Join(dir, "config.yaml"), answer: filepath.Join(dir, "answer.json")}
	write(t, filepath.Join(dir, "github.secret"), "s3cret\n", 0o600)
	write(t, filepath.Join(dir, "key"), "key", 0o600)
	write(t, filepath.Join(dir, "hosts"), "hosts", 0o644)
	write(t, e.answer, "{}", 0o600)
	body := "listen: 127.0.0.1:8080\ncontrol_socket: " + dir + "/c.sock\ndata_dir: " + dir + "/data\n" +
		"webhooks:\n  github:\n    secret_file: " + dir + "/github.secret\n" +
		"config_sources:\n  platform:\n    command: [/bin/cat, " + e.answer + "]\n    namespace: ns-1\n" +
		"catalog:\n  owners: [owner-1]\n  allowed_hosts: [\"10.0.0.0/24\", \"*.example.org\", web.example.com]\n" +
		"  ssh_keys: {k1: " + dir + "/key}\n  known_hosts: {h1: " + dir + "/hosts}\n" +
		"  secrets:\n    s1: {command: [/usr/bin/true]}\n" + local
	write(t, e.cfg, body, 0o600)
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.sync = &Syncer{ConfigPath: e.cfg, Name: "platform", Source: cfg.ConfigSources["platform"], Catalog: cfg.Catalog,
		StateDir: filepath.Join(dir, "state"), Reload: func() (string, error) { e.reloads++; return "ok", nil },
		Now: func() time.Time { return time.Date(2026, 11, 17, 10, 0, 0, 0, time.UTC) }}
	return e
}

func revision(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// say writes what the source answers: the applications given, with the revision of the text.
func (e *env) say(apps ...map[string]any) {
	e.t.Helper()
	if apps == nil {
		apps = []map[string]any{}
	}
	e.sayRaw(map[string]any{"schema_version": 1, "namespace": "ns-1", "status": "ok", "applications": apps})
}

func (e *env) sayRaw(doc map[string]any) {
	e.t.Helper()
	if _, ok := doc["revision"]; !ok {
		b, _ := json.Marshal(doc["applications"])
		doc["revision"] = revision(string(b))
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		e.t.Fatal(err)
	}
	write(e.t, e.answer, string(raw), 0o600)
}

func app(id, repo string, targets ...map[string]any) map[string]any {
	ts := make([]any, len(targets))
	for i, t := range targets {
		ts[i] = t
	}
	return map[string]any{"id": id, "owner_id": "owner-1",
		"repository": map[string]any{"provider": "github", "owner": "acme", "name": repo, "branches": []string{"main"}, "installation_ids": []int64{7}},
		"targets":    ts}
}

func target(name, host string) map[string]any {
	return map[string]any{"name": name, "host": host, "port": 22, "user": "deploy", "upload_dir": "dymploy-uploads",
		"ssh_key_ref": "k1", "known_hosts_ref": "h1"}
}

func (e *env) run(dry bool) (Result, error) {
	e.t.Helper()
	return e.sync.Run(context.Background(), dry)
}

func (e *env) generated() string {
	raw, err := os.ReadFile(e.sync.DropInPath())
	if err != nil {
		return ""
	}
	return string(raw)
}

func TestSyncWritesTheTargetsAndThePolicyOfTheAnswer(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")), app("a2", "blog", target("production", "10.0.0.7"), target("web", "www.example.org")))
	res, err := e.run(false)
	if err != nil || !res.Changed || strings.Join(res.Added, ",") != "production,web" || res.Rules != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if e.reloads != 1 {
		t.Fatalf("the daemon is told once, %d", e.reloads)
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	prod := cfg.Targets["production"]
	if prod.Host != "10.0.0.7" || prod.User != "deploy" || prod.KeyFile != e.dir+"/key" || prod.KnownHosts != e.dir+"/hosts" || len(prod.Allow) != 2 {
		t.Fatalf("%+v", prod)
	}
	if len(cfg.Targets["web"].Allow) != 1 || len(cfg.Policy) != 2 || cfg.Policy[0].Repositories[0] != "blog" && cfg.Policy[0].Repositories[0] != "shop" {
		t.Fatalf("%+v %+v", cfg.Targets["web"], cfg.Policy)
	}
	if st, _ := e.sync.ReadState(); st.Revision != res.Revision || st.LastError != "" || st.AppliedAt.IsZero() {
		t.Fatalf("%+v", st)
	}
	if info, _ := os.Stat(e.sync.DropInPath()); info.Mode().Perm()&0o027 != 0 {
		t.Fatalf("the drop-in must not be open to others: %v", info.Mode())
	}
}

func TestSyncDoesNothingWhenNothingChanged(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	before := e.generated()
	res, err := e.run(false)
	if err != nil || res.Changed || e.reloads != 1 || e.generated() != before {
		t.Fatalf("res=%+v err=%v reloads=%d", res, err, e.reloads)
	}
}

func TestSyncDryRunShowsWhatWouldChangeAndChangesNothing(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	res, err := e.run(true)
	if err != nil || !res.Changed || len(res.Added) != 1 || e.generated() != "" || e.reloads != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if st, _ := e.sync.ReadState(); !st.CheckedAt.IsZero() {
		t.Fatal("a dry run remembers nothing")
	}
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	e.say(app("a1", "shop", target("production", "10.0.0.8")), app("a2", "blog", target("web", "web.example.com")))
	res, _ = e.run(true)
	if strings.Join(res.Updated, ",") != "production" || strings.Join(res.Added, ",") != "web" {
		t.Fatalf("%+v", res)
	}
	e.say()
	res, _ = e.run(true)
	if strings.Join(res.Removed, ",") != "production" {
		t.Fatalf("%+v", res)
	}
}

func TestAnAnswerWithoutApplicationsRemovesWhatTheSourceHad(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	e.say()
	res, err := e.run(false)
	if err != nil || strings.Join(res.Removed, ",") != "production" {
		t.Fatalf("%+v %v", res, err)
	}
	cfg, err := config.Load(e.cfg)
	if err != nil || len(cfg.Targets) != 0 || len(cfg.Policy) != 0 {
		t.Fatalf("%+v %v", cfg, err)
	}
}

// What the catalogue does not allow refuses the whole answer, and what was there stays as it was.
func TestAnAnswerThatAsksForMoreThanTheCatalogueAllowsChangesNothing(t *testing.T) {
	good := app("a1", "shop", target("production", "10.0.0.7"))
	bad := func(mut func(a map[string]any)) map[string]any {
		a := app("a2", "blog", target("web", "10.0.0.9"))
		mut(a)
		return a
	}
	setTarget := func(a map[string]any, k string, v any) { a["targets"].([]any)[0].(map[string]any)[k] = v }
	setRepo := func(a map[string]any, k string, v any) { a["repository"].(map[string]any)[k] = v }
	cases := map[string]struct {
		apps []map[string]any
		want string
	}{
		"owner not accepted":     {[]map[string]any{good, bad(func(a map[string]any) { a["owner_id"] = "intruder" })}, "catalog.owners"},
		"host out of the range":  {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "host", "192.168.1.5") })}, "allowed_hosts"},
		"name of a host":         {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "host", "example.org") })}, "allowed_hosts"},
		"unknown key":            {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "ssh_key_ref", "mine") })}, "ssh_key_ref"},
		"unknown known_hosts":    {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "known_hosts_ref", "mine") })}, "known_hosts_ref"},
		"unknown secrets":        {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "secrets_ref", "mine") })}, "secrets_ref"},
		"a path instead of name": {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "ssh_key_ref", "/etc/shadow") })}, "ssh_key_ref"},
		"wildcard branch":        {[]map[string]any{good, bad(func(a map[string]any) { setRepo(a, "branches", []string{"*"}) })}, "patterns"},
		"no references":          {[]map[string]any{good, bad(func(a map[string]any) { setRepo(a, "branches", []string{}) })}, "nothing could be built"},
		"bad repository":         {[]map[string]any{good, bad(func(a map[string]any) { setRepo(a, "name", "../x") })}, "repository"},
		"no targets":             {[]map[string]any{good, bad(func(a map[string]any) { a["targets"] = []any{} })}, "no targets"},
		"repeated application":   {[]map[string]any{good, good}, "repeated"},
		"same name, other host":  {[]map[string]any{good, bad(func(a map[string]any) { setTarget(a, "name", "production") })}, "differently"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "")
			e.say(good)
			if _, err := e.run(false); err != nil {
				t.Fatal(err)
			}
			before := e.generated()
			e.say(c.apps...)
			_, err := e.run(false)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
			if e.generated() != before || e.reloads != 1 {
				t.Fatal("a refused answer must change nothing")
			}
			if st, _ := e.sync.ReadState(); st.LastError == "" || st.LastErrorAt.IsZero() || st.Revision == "" {
				t.Fatalf("the failure is remembered, and the revision in force with it: %+v", st)
			}
		})
	}
}

func TestAnAnswerThatIsNotForThisSourceOrNotValidIsRefused(t *testing.T) {
	good := []map[string]any{app("a1", "shop", target("production", "10.0.0.7"))}
	cases := map[string]func(e *env){
		"other namespace": func(e *env) { e.sayRaw(map[string]any{"schema_version": 1, "namespace": "ns-2", "applications": good}) },
		"schema version":  func(e *env) { e.sayRaw(map[string]any{"schema_version": 2, "namespace": "ns-1", "applications": good}) },
		"status": func(e *env) {
			e.sayRaw(map[string]any{"schema_version": 1, "namespace": "ns-1", "status": "maintenance", "applications": good})
		},
		"revision": func(e *env) {
			e.sayRaw(map[string]any{"schema_version": 1, "namespace": "ns-1", "revision": "abc", "applications": good})
		},
		"no applications": func(e *env) { e.sayRaw(map[string]any{"schema_version": 1, "namespace": "ns-1"}) },
		"not json":        func(e *env) { write(e.t, e.answer, "<html>", 0o600) },
		"two documents":   func(e *env) { write(e.t, e.answer, "{\"schema_version\":1} {}", 0o600) },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "")
			set(e)
			if _, err := e.run(false); err == nil || e.generated() != "" || e.reloads != 0 {
				t.Fatalf("%v", err)
			}
		})
	}
}

// What the catalogue accepts can still collide with what the administrator wrote: loading the whole configuration catches it.
func TestATargetThatCollidesWithALocalOneRefusesTheAnswer(t *testing.T) {
	e := newEnv(t, "targets:\n  production:\n    host: 10.0.0.1\n    user: ops\n    key_file: /tmp/k\n    known_hosts: /tmp/h\n    allow:\n      - {provider: github, owner: acme, repositories: [x], branches: [main]}\n")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	_, err := e.run(false)
	if err == nil || !strings.Contains(err.Error(), "targets.production") {
		t.Fatalf("%v", err)
	}
	if e.generated() != "" || e.reloads != 0 {
		t.Fatal("nothing is written")
	}
}

func TestThePolicyOfAnAppOnlyForManualRunsIgnoresWebhooks(t *testing.T) {
	e := newEnv(t, "")
	manual := app("a1", "shop", target("production", "10.0.0.7"))
	manual["manual_only"] = true
	e.say(manual)
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(e.cfg)
	if err != nil || cfg.Policy[0].Webhook == nil || *cfg.Policy[0].Webhook {
		t.Fatalf("%+v %v", cfg.Policy, err)
	}
}

func TestSecretsComeFromTheCatalogueNeverFromTheAnswer(t *testing.T) {
	e := newEnv(t, "")
	t1 := target("production", "10.0.0.7")
	t1["secrets_ref"] = "s1"
	t1["secrets_command"] = []string{"/bin/sh", "-c", "evil"} // not part of the contract: ignored
	e.say(app("a1", "shop", t1))
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(e.cfg)
	if s := cfg.Targets["production"].Secrets; s == nil || len(s.Command) != 1 || s.Command[0] != "/usr/bin/true" {
		t.Fatalf("%+v", s)
	}
	if strings.Contains(e.generated(), "evil") {
		t.Fatal("what the answer says beyond the contract must not reach the file")
	}
}

func TestTooManyTargetsRefuseTheAnswer(t *testing.T) {
	e := newEnv(t, "")
	e.sync.Catalog.MaxTargets = 1
	e.say(app("a1", "shop", target("production", "10.0.0.7"), target("web", "10.0.0.8")))
	if _, err := e.run(false); err == nil || !strings.Contains(err.Error(), "allows 1") {
		t.Fatalf("%v", err)
	}
}

// When the daemon does not accept the new file, the previous one is back in place and the daemon is told again.
func TestARefusedReloadPutsTheLastGoodFileBack(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	good := e.generated()
	e.sync.Reload = func() (string, error) {
		e.reloads++
		if e.reloads == 2 {
			return "", errors.New("key file missing")
		}
		return "ok", nil
	}
	e.say(app("a1", "shop", target("production", "10.0.0.9")))
	_, err := e.run(false)
	if err == nil || !strings.Contains(err.Error(), "key file missing") {
		t.Fatalf("%v", err)
	}
	if e.generated() != good || e.reloads != 3 {
		t.Fatalf("the last good file must be back and loaded again (reloads=%d)", e.reloads)
	}
	// The first sync of a source that the daemon refuses leaves no file at all.
	f := newEnv(t, "")
	f.sync.Reload = func() (string, error) { return "", errors.New("no") }
	f.say(app("a1", "shop", target("production", "10.0.0.7")))
	if _, err := f.run(false); err == nil || f.generated() != "" {
		t.Fatalf("%v", err)
	}
}

func TestASourceThatIsDownKeepsTheLastGoodConfiguration(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	good := e.generated()
	e.sync.Source.Command = []string{"/usr/bin/false"}
	_, err := e.run(false)
	if !errors.Is(err, ErrSource) || e.generated() != good {
		t.Fatalf("%v", err)
	}
	st, _ := e.sync.ReadState()
	if st.LastError == "" || st.Revision == "" {
		t.Fatalf("%+v", st)
	}
	// And when it is back, the error is cleared.
	e.sync.Source.Command = []string{"/bin/cat", e.answer}
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	if st, _ := e.sync.ReadState(); st.LastError != "" {
		t.Fatalf("%+v", st)
	}
}

func TestOnlyOneSynchronisationRunsAtATime(t *testing.T) {
	e := newEnv(t, "")
	unlock, err := e.sync.lock()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := e.run(false); err == nil || !strings.Contains(err.Error(), "another synchronisation") {
		t.Fatalf("%v", err)
	}
}

func TestAnAnswerLargerThanTheLimitIsRefused(t *testing.T) {
	e := newEnv(t, "")
	write(t, e.answer, strings.Repeat(" ", MaxAnswer+10), 0o600)
	if _, err := e.run(false); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("%v", err)
	}
}

func TestAnHTTPSSourceIsAskedWithItsToken(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	var gotAuth string
	status := http.StatusOK
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if status != http.StatusOK {
			http.Error(w, "no", status)
			return
		}
		raw, _ := os.ReadFile(e.answer)
		w.Write(raw)
	}))
	defer srv.Close()
	token := filepath.Join(e.dir, "token")
	write(t, token, "tok-123\n", 0o600)
	e.sync.Source = config.SourceConfig{URL: srv.URL, CredentialFile: token, Namespace: "ns-1"}
	e.sync.Client = srv.Client()
	if _, err := e.run(false); err != nil || gotAuth != "Bearer tok-123" {
		t.Fatalf("auth=%q err=%v", gotAuth, err)
	}
	good := e.generated()
	for _, code := range []int{401, 503} {
		status = code
		if _, err := e.run(false); !errors.Is(err, ErrSource) || e.generated() != good {
			t.Fatalf("%d: %v", code, err)
		}
	}
	// A redirect is not followed: the token would go where the source did not say.
	status = http.StatusOK
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL, http.StatusFound)
	}))
	defer redirect.Close()
	e.sync.Source.URL = redirect.URL
	e.sync.Client = nil // the default client: it must not follow redirects
	if _, err := e.run(false); err == nil {
		t.Fatal("a redirect must not be followed")
	}
	// A token that others can read is refused before anything is sent.
	e.sync.Source.URL = srv.URL
	e.sync.Client = srv.Client()
	os.Chmod(token, 0o644)
	if _, err := e.run(false); err == nil || !strings.Contains(err.Error(), "readable by other") {
		t.Fatalf("%v", err)
	}
}

func TestACommandSourceGetsOnlyItsEnvFile(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", target("production", "10.0.0.7")))
	script := filepath.Join(e.dir, "ask.sh")
	write(t, script, "#!/bin/sh\necho \"$ASK_TOKEN\" > "+e.dir+"/seen\nenv > "+e.dir+"/env\ncat "+e.answer+"\n", 0o755)
	envf := filepath.Join(e.dir, "ask.env")
	write(t, envf, "ASK_TOKEN=abc\n", 0o600)
	t.Setenv("SOMETHING_ELSE", "leaks")
	e.sync.Source = config.SourceConfig{Command: []string{script}, EnvFile: envf, Namespace: "ns-1"}
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	seen, _ := os.ReadFile(filepath.Join(e.dir, "seen"))
	env, _ := os.ReadFile(filepath.Join(e.dir, "env"))
	if strings.TrimSpace(string(seen)) != "abc" || strings.Contains(string(env), "SOMETHING_ELSE") {
		t.Fatalf("seen=%q env=%q", seen, env)
	}
}

func withSource(t map[string]any, project, env, deployment string) map[string]any {
	t["secrets_ref"] = "s1"
	t["secrets_source"] = map[string]any{"project": project, "environment": env, "deployment": deployment}
	return t
}

func TestTheSourceOfTheSecretsReachesTheTarget(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", withSource(target("production", "10.0.0.7"), "My Shop", "prod", "web")))
	if _, err := e.run(false); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(e.cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Targets["production"].Secrets
	if s == nil || s.Source == nil || *s.Source != (config.SecretsSource{Project: "My Shop", Environment: "prod", Deployment: "web"}) {
		t.Fatalf("%+v", s)
	}
	// The command is still the one of the catalogue: the answer only says whose secrets.
	if len(s.Command) != 1 || s.Command[0] != "/usr/bin/true" {
		t.Fatalf("%+v", s)
	}
	// A new source for the same target is a change of that target.
	e.say(app("a1", "shop", withSource(target("production", "10.0.0.7"), "My Shop", "prod", "")))
	res, err := e.run(true)
	if err != nil || strings.Join(res.Updated, ",") != "production" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestTwoAppsThatReadDifferentSecretsCannotShareATarget(t *testing.T) {
	e := newEnv(t, "")
	e.say(app("a1", "shop", withSource(target("production", "10.0.0.7"), "shop", "prod", "")),
		app("a2", "blog", withSource(target("production", "10.0.0.7"), "blog", "prod", "")))
	if _, err := e.run(false); err == nil || !strings.Contains(err.Error(), "differently") {
		t.Fatalf("%v", err)
	}
}

func TestABadSourceOfTheSecretsRefusesTheAnswer(t *testing.T) {
	for name, src := range map[string][3]string{
		"no project": {"", "prod", ""},
		"no env":     {"shop", "", ""},
		"newline":    {"shop\nX=1", "prod", ""},
		"control":    {"shop", "pr\x00od", ""},
		"very long":  {strings.Repeat("a", 201), "prod", ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, "")
			e.say(app("a1", "shop", withSource(target("production", "10.0.0.7"), src[0], src[1], src[2])))
			if _, err := e.run(false); err == nil || e.generated() != "" {
				t.Fatalf("%v", err)
			}
		})
	}
}

func TestACatalogueEntryCannotCarryASource(t *testing.T) {
	c := config.Default()
	c.Catalog = config.CatalogConfig{Secrets: map[string]config.SecretsConfig{
		"s1": {Command: []string{"/usr/bin/true"}, Source: &config.SecretsSource{Project: "x", Environment: "prod"}},
	}}
	c.ConfigSources = nil
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "catalog.secrets.s1") {
		t.Fatalf("%v", err)
	}
}
