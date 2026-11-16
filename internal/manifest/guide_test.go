package manifest

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"testing"
)

// The guide of the repository (docs/guide) is what Dymmer shows on its page of dymploy, taken at the tag of each release
// (backlog dymmer #470): both languages, with the same sections, and every definition in it one that dymploy accepts.

func guideFile(t *testing.T, lang string) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	b, err := os.ReadFile(filepath.Join(filepath.Dir(file), "..", "..", "docs", "guide", "guide."+lang+".md"))
	if err != nil {
		t.Fatalf("the guide in %q: %v", lang, err)
	}
	return string(b)
}

var anchor = regexp.MustCompile(`(?m)^\{: #([a-z-]+)\}$`)

func TestTheGuideHasTheSameSectionsInBothLanguages(t *testing.T) {
	anchors := func(lang string) []string {
		var out []string
		for _, m := range anchor.FindAllStringSubmatch(guideFile(t, lang), -1) {
			out = append(out, m[1])
		}
		return out
	}
	en, es := anchors("en"), anchors("es")
	if !slices.Equal(en, es) {
		t.Fatalf("the sections differ: en %v, es %v", en, es)
	}
	// Other screens of Dymmer link to these sections: they are part of the contract of the guide.
	for _, want := range []string{"how", "repository", "elixir", "static", "targets", "params", "refs", "servers", "try", "accept", "states"} {
		if !slices.Contains(en, want) {
			t.Errorf("the guide has no section #%s", want)
		}
	}
}

func TestEveryDefinitionOfTheGuideIsValid(t *testing.T) {
	block := regexp.MustCompile("(?s)```yaml\n(.*?)```")
	// A snippet that shows only the deploy part is completed with a build, as it would be in a file.
	const head = "version: 1\nbuild:\n  image: {from: alpine:3}\n  steps:\n    - run: mkdir -p out && echo x > out/app\nartifact:\n  paths: [out/app]\n"
	for _, lang := range []string{"en", "es"} {
		blocks := block.FindAllStringSubmatch(guideFile(t, lang), -1)
		if len(blocks) < 3 {
			t.Fatalf("%s: expected the examples of the guide, found %d", lang, len(blocks))
		}
		for i, m := range blocks {
			src := m[1]
			if len(src) < 8 || src[:8] != "version:" {
				src = head + src
			}
			if _, err := Parse([]byte(src)); err != nil {
				t.Errorf("%s, example %d does not validate: %v\n%s", lang, i+1, err, src)
			}
		}
	}
}
