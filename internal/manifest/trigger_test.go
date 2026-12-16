package manifest

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dymmer-code/dymploy/internal/provider"
)

func TestFindAll(t *testing.T) {
	fsys := fstest.MapFS{
		"dymploy.yaml":          {Data: []byte("version: 1\n")},
		"dymploy.d/web.yaml":    {Data: []byte("version: 1\n")},
		"dymploy.d/blog.yml":    {Data: []byte("version: 1\n")},
		"dymploy.d/README.md":   {Data: []byte("ignore\n")},
		"dymploy.d/sub/x.yaml":  {Data: []byte("ignore\n")},
	}
	got, err := FindAll(fsys)
	if err != nil {
		t.Fatalf("FindAll: %v", err)
	}
	want := []string{"dymploy.yaml", "dymploy.d/blog.yml", "dymploy.d/web.yaml"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFindAllDropInOnly(t *testing.T) {
	fsys := fstest.MapFS{
		"dymploy.d/blog.yaml": {Data: []byte("version: 1\n")},
	}
	got, err := FindAll(fsys)
	if err != nil {
		t.Fatalf("FindAll: %v", err)
	}
	if !slices.Equal(got, []string{"dymploy.d/blog.yaml"}) {
		t.Fatalf("got %v", got)
	}
}

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pat, val string
		want     bool
	}{
		{"blog/**", "blog/posts/hello.md", true},
		{"blog/**", "blog/lambdapad.exs", true},
		{"blog/**", "web/mix.exs", false},
		{"web/*.ex", "web/a.ex", true},
		{"web/*.ex", "web/sub/a.ex", false},
		{"**/posts/*.md", "blog/posts/a.md", true},
		{"**/posts/*.md", "posts/a.md", true},
		{"release/*", "release/v1", true},
		{"release/*", "release/v1/sub", false},
		{"v?.0", "v1.0", true},
		{"v?.0", "v10.0", false},
	}
	for _, tc := range cases {
		if got := MatchGlob(tc.pat, tc.val); got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pat, tc.val, got, tc.want)
		}
	}
}

func TestMatches(t *testing.T) {
	const yamlSrc = `version: 1
on:
  branches: [main, "release/*"]
  paths: ["blog/**", "!blog/README.md"]
build:
  image: {from: "alpine:3"}
  steps: [{run: "true"}]
`
	m, err := Parse([]byte(yamlSrc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	evMatch := provider.Event{
		Branch: "main", ChangedFiles: "blog/posts/p1.md", HasFileList: true,
	}
	if ok, reason := m.Matches(evMatch); !ok {
		t.Fatalf("expected match, got false (%s)", reason)
	}

	evWrongBranch := provider.Event{
		Branch: "feat/x", ChangedFiles: "blog/posts/p1.md", HasFileList: true,
	}
	if ok, _ := m.Matches(evWrongBranch); ok {
		t.Fatalf("expected branch mismatch")
	}

	evExcluded := provider.Event{
		Branch: "main", ChangedFiles: "blog/README.md", HasFileList: true,
	}
	if ok, _ := m.Matches(evExcluded); ok {
		t.Fatalf("expected excluded path not to match")
	}

	evOtherPath := provider.Event{
		Branch: "main", ChangedFiles: "web/mix.exs", HasFileList: true,
	}
	if ok, _ := m.Matches(evOtherPath); ok {
		t.Fatalf("expected web/mix.exs not to match blog/**")
	}

	evManual := provider.Event{Branch: "main", HasFileList: false}
	if ok, reason := m.Matches(evManual); !ok {
		t.Fatalf("expected manual run without file list to match, got %s", reason)
	}
}

func TestValidateOnErrors(t *testing.T) {
	const bad = `version: 1
on:
  paths: ["/etc/passwd", "../secret"]
build:
  image: {from: "alpine:3"}
  steps: [{run: "true"}]
`
	_, err := Parse([]byte(bad))
	if err == nil || !strings.Contains(err.Error(), "on.paths[0]") || !strings.Contains(err.Error(), "on.paths[1]") {
		t.Fatalf("expected on.paths errors, got %v", err)
	}
}
