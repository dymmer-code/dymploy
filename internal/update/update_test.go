package update

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// releases serves one release, v2.0.0, as the releases pages of a repository do.
func releases(t *testing.T, script string, sumOf func([]byte) string) *httptest.Server {
	t.Helper()
	name := "dymploy_v2.0.0_linux_amd64"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct{ path, body string }{{name + "/README.md", "r"}, {name + "/dymploy", script}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.path, Mode: 0o755, Size: int64(len(f.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f.body)); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	gz.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/tag/v2.0.0", http.StatusFound) })
	mux.HandleFunc("/download/v2.0.0/checksums.txt", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("0000  other.tar.gz\n" + sumOf(buf.Bytes()) + "  " + name + ".tar.gz\n"))
	})
	mux.HandleFunc("/download/v2.0.0/"+name+".tar.gz", func(w http.ResponseWriter, _ *http.Request) { w.Write(buf.Bytes()) })
	s := httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

const good = "#!/bin/sh\necho v2.0.0\n"

func installed(t *testing.T) (exe, link string) {
	t.Helper()
	dir := t.TempDir()
	exe, link = filepath.Join(dir, "dymploy.real"), filepath.Join(dir, "dymploy")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(exe, link); err != nil {
		t.Fatal(err)
	}
	return exe, link
}

func updater(s *httptest.Server, exe string) Updater {
	return Updater{URL: s.URL, OS: "linux", Arch: "amd64", Executable: exe}
}

func TestLatestIsTheTagThatTheLatestPageLeadsTo(t *testing.T) {
	s := releases(t, good, sum)
	v, err := updater(s, "").Latest(context.Background())
	if err != nil || v != "v2.0.0" {
		t.Fatalf("%q %v", v, err)
	}
}

func TestInstallReplacesTheExecutableBehindALinkAndKeepsTheOldOne(t *testing.T) {
	s := releases(t, good, sum)
	exe, link := installed(t)
	if err := updater(s, link).Install(context.Background(), "v2.0.0"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{exe: good, exe + ".previous": "old"} {
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Fatalf("%s: %q %v", path, got, err)
		}
	}
	if info, _ := os.Stat(exe); info.Mode().Perm() != 0o755 {
		t.Fatalf("mode %v", info.Mode())
	}
	if target, err := os.Readlink(link); err != nil || filepath.Base(target) != "dymploy.real" {
		t.Fatalf("the link changed: %q %v", target, err)
	}
}

func TestNothingChangesWhenTheDownloadCannotBeTrusted(t *testing.T) {
	for name, c := range map[string]struct {
		script, version, want string
		sum                   func([]byte) string
	}{
		"wrong checksum":     {good, "v2.0.0", "SHA-256", func([]byte) string { return strings.Repeat("a", 64) }},
		"another version":    {"#!/bin/sh\necho v9\n", "v2.0.0", "says it is", sum},
		"does not run":       {"#!/bin/sh\nexit 1\n", "v2.0.0", "does not run", sum},
		"no such release":    {good, "v3.0.0", "404", sum},
		"not a version name": {good, "../x", "not a version", sum},
	} {
		s := releases(t, c.script, c.sum)
		exe, _ := installed(t)
		err := updater(s, exe).Install(context.Background(), c.version)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
		if got, _ := os.ReadFile(exe); string(got) != "old" {
			t.Errorf("%s: the executable changed", name)
		}
		if left, _ := os.ReadDir(filepath.Dir(exe)); len(left) != 2 {
			t.Errorf("%s: files left behind: %v", name, left)
		}
	}
}
