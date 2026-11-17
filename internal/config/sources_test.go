package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourcesAndCatalogAreChecked(t *testing.T) {
	ok := SourceConfig{URL: "https://dymmer.test/builders/configuration", CredentialFile: "/etc/dymploy/token"}
	bad := map[string]SourceConfig{
		"both":            {URL: ok.URL, CredentialFile: ok.CredentialFile, Command: []string{"/bin/true"}},
		"neither":         {},
		"http":            {URL: "http://dymmer.test/x", CredentialFile: ok.CredentialFile},
		"userinfo":        {URL: "https://u:p@dymmer.test/x", CredentialFile: ok.CredentialFile},
		"no credential":   {URL: ok.URL},
		"relative cred":   {URL: ok.URL, CredentialFile: "token"},
		"env for url":     {URL: ok.URL, CredentialFile: ok.CredentialFile, EnvFile: "/e"},
		"relative cmd":    {Command: []string{"cat"}},
		"cred for cmd":    {Command: []string{"/bin/cat"}, CredentialFile: "/t"},
		"too fast":        {URL: ok.URL, CredentialFile: ok.CredentialFile, Interval: time.Second},
		"too slow":        {URL: ok.URL, CredentialFile: ok.CredentialFile, Interval: 48 * time.Hour},
		"relative envfil": {Command: []string{"/bin/cat"}, EnvFile: "e"},
	}
	for name, s := range bad {
		if s.validate() == nil {
			t.Errorf("%s must be refused", name)
		}
	}
	if err := ok.validate(); err != nil {
		t.Fatal(err)
	}
	if (SourceConfig{}).IntervalOrDefault() != 5*time.Minute {
		t.Fatal("the default interval is five minutes")
	}
	if err := (SourceConfig{Command: []string{"/bin/cat", "x"}, EnvFile: "/e"}).validate(); err != nil {
		t.Fatal(err)
	}

	cats := map[string]CatalogConfig{
		"owner empty":   {Owners: []string{""}},
		"host junk":     {AllowedHosts: []string{"a b"}},
		"host star":     {AllowedHosts: []string{"*"}},
		"key relative":  {SSHKeys: map[string]string{"k": "key"}},
		"key name":      {SSHKeys: map[string]string{"../k": "/key"}},
		"hosts file":    {KnownHosts: map[string]string{"h": "hosts"}},
		"secret cmd":    {Secrets: map[string]SecretsConfig{"s": {Command: []string{"get"}}}},
		"secret none":   {Secrets: map[string]SecretsConfig{"s": {}}},
		"secret time":   {Secrets: map[string]SecretsConfig{"s": {Command: []string{"/bin/true"}, Timeout: time.Hour}}},
		"too many":      {MaxTargets: 5000},
		"negative many": {MaxTargets: -1},
	}
	for name, c := range cats {
		if c.validate() == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestASourceNeedsAnOwnerToAcceptAnything(t *testing.T) {
	c := Default()
	c.ConfigSources = map[string]SourceConfig{"platform": {Command: []string{"/bin/cat", "x"}}}
	if err := c.validateSources(); err == nil || !strings.Contains(err.Error(), "catalog.owners") {
		t.Fatalf("%v", err)
	}
	c.Catalog.Owners = []string{"o"}
	if err := c.validateSources(); err != nil {
		t.Fatal(err)
	}
	c.ConfigSources["Bad_Name"] = c.ConfigSources["platform"]
	if err := c.validateSources(); err == nil {
		t.Fatal("a name that cannot be a file name is refused")
	}
}

func TestHostAllowedNeverResolvesNames(t *testing.T) {
	c := CatalogConfig{AllowedHosts: []string{"10.0.0.0/24", "*.example.org", "web.example.com", "2001:db8::1"}}
	for host, want := range map[string]bool{
		"10.0.0.7": true, "10.0.1.7": false, "10.0.0.255": true,
		"www.example.org": true, "a.b.example.org": true, "example.org": false, "evilexample.org": false,
		"web.example.com": true, "other.example.com": false,
		"2001:db8::1": true, "2001:db8::2": false, "": false,
	} {
		if got := c.HostAllowed(host); got != want {
			t.Errorf("%q: got %v, want %v", host, got, want)
		}
	}
	// A "*." entry is for names: an address is not "under" it.
	if (CatalogConfig{AllowedHosts: []string{"*.0.7"}}).HostAllowed("10.0.0.7") {
		t.Fatal("an address is not a subdomain")
	}
}

func TestLoadWithReplacesAndAddsDropIns(t *testing.T) {
	dir := t.TempDir()
	main := dir + "/config.yaml"
	writeFile(t, main, "listen: 127.0.0.1:8080\ndata_dir: "+dir+"/d\ncontrol_socket: "+dir+"/c.sock\n")
	writeFile(t, dir+"/config.d/10-a.yaml", "policy:\n  - {provider: github, owner: a, repositories: [x], branches: [main]}\n")
	// Without webhooks a policy for github is refused: that is what this checks, on a file that is not on disk.
	withWebhook := "webhooks:\n  github:\n    secret_file: " + dir + "/s\n"
	writeFile(t, dir+"/s", "x\n")
	writeFile(t, dir+"/config.d/05-w.yaml", withWebhook)
	c, err := LoadWith(main, map[string][]byte{dir + "/config.d/20-new.yaml": []byte("policy:\n  - {provider: github, owner: b, repositories: [y], branches: [main]}\n")})
	if err != nil || len(c.Policy) != 2 {
		t.Fatalf("%v %+v", err, c)
	}
	c, err = LoadWith(main, map[string][]byte{dir + "/config.d/10-a.yaml": []byte("policy: []\n")})
	if err != nil || len(c.Policy) != 0 {
		t.Fatalf("a file replaced: %v %+v", err, c)
	}
	c, err = LoadWith(main, map[string][]byte{dir + "/config.d/10-a.yaml": nil})
	if err != nil || len(c.Policy) != 0 {
		t.Fatalf("a file removed: %v %+v", err, c)
	}
	// The disk is untouched.
	if c, err = Load(main); err != nil || len(c.Policy) != 1 {
		t.Fatalf("%v %+v", err, c)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
}
