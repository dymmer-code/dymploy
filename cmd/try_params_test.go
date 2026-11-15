package cmd

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// Backlog dymploy #42: `dymploy try --params-file` gives a local run the build params an application would bring.

func TestParseParamsFile(t *testing.T) {
	got, err := parseParamsFile(strings.NewReader(`# the params of a try
VITE_API_URL=https://dev.example/a?b=c

EMPTY=
QUOTED="two words"
SINGLE='it is'
  SPACED  =  kept as written
`))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"VITE_API_URL": "https://dev.example/a?b=c", "EMPTY": "", "QUOTED": "two words", "SINGLE": "it is", "SPACED": "kept as written"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for name, in := range map[string]string{
		"no equals":      "JUSTANAME\n",
		"dymploy's name": "DYMPLOY_COMMIT=x\n",
		"not a name":     "A-B=x\n",
		"repeated":       "A=1\nA=2\n",
		"a huge value":   "A=" + strings.Repeat("x", 5000) + "\n",
	} {
		if _, err := parseParamsFile(strings.NewReader(in)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestBuildParamsAreAddedToTheRunnersParams(t *testing.T) {
	raw, err := withBuildParams([]byte(`{"limits":{"memory":"2g"},"depth":1}`), map[string]string{"A": "1"})
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Limits      struct{ Memory string } `json:"limits"`
		Depth       int                     `json:"depth"`
		BuildParams map[string]string       `json:"build_params"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Limits.Memory != "2g" || p.Depth != 1 || p.BuildParams["A"] != "1" {
		t.Fatalf("%s %v", raw, err)
	}
	raw, err = withBuildParams(nil, map[string]string{"A": "1"})
	if err != nil || !strings.Contains(string(raw), `"build_params":{"A":"1"}`) {
		t.Fatalf("with no params of the runner: %s %v", raw, err)
	}
	raw, err = withBuildParams([]byte(`{"depth":1}`), nil)
	if err != nil || string(raw) != `{"depth":1}` {
		t.Fatalf("nothing to add leaves the params as they are: %s %v", raw, err)
	}
}

func TestTryRefusesAnUnusableParamsFile(t *testing.T) {
	dir := project(t, "git@github.com:acme/shop")
	fakeEngine(t, "0")
	bad := filepath.Join(t.TempDir(), "params.env")
	write(t, filepath.Dir(bad), filepath.Base(bad), "DYMPLOY_COMMIT=x\n")
	if _, _, err := run(t, context.Background(), "try", dir, "--out", t.TempDir(), "--params-file", bad); err == nil || !strings.Contains(err.Error(), "DYMPLOY_COMMIT") {
		t.Fatalf("a name that is dymploy's must be refused before anything runs: %v", err)
	}
	if _, _, err := run(t, context.Background(), "try", dir, "--out", t.TempDir(), "--params-file", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing file")
	}
}

func TestTryRunsWithTheParamsOfAFile(t *testing.T) {
	dir := project(t, "git@github.com:acme/shop")
	fakeEngine(t, "0")
	good := filepath.Join(t.TempDir(), "params.env")
	write(t, filepath.Dir(good), filepath.Base(good), "VITE_API_URL=https://dev.example\nMIGRATE=no\n")
	out, _, err := run(t, context.Background(), "try", dir, "--out", t.TempDir(), "--params-file", good)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "build params: MIGRATE, VITE_API_URL") || strings.Contains(out, "dev.example") {
		t.Fatalf("the log says the names and never the values:\n%s", out)
	}
}
