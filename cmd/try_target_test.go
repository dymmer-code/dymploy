package cmd

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

// Backlog dymploy #46: a definition may name no target, and an application says where it goes. `dymploy try --target`
// plays the application: the targets it is given are the destinations of the run, exactly as an accepted application's.

func TestTryTargetsAreTheDestinationsOfAnApplication(t *testing.T) {
	raw, err := withAllowedTargets([]byte(`{"depth":1,"build_params":{"A":"1"}}`), []string{"staging", "production"})
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Depth       int               `json:"depth"`
		BuildParams map[string]string `json:"build_params"`
		Allowed     []string          `json:"allowed_targets"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || p.Depth != 1 || p.BuildParams["A"] != "1" || strings.Join(p.Allowed, ",") != "staging,production" {
		t.Fatalf("the order is the order of the destinations, and the rest is kept: %s %v", raw, err)
	}
	if raw, err = withAllowedTargets(nil, []string{"one"}); err != nil || string(raw) != `{"allowed_targets":["one"]}` {
		t.Fatalf("%s %v", raw, err)
	}
	// without --target the run is an ordinary one: no destinations are added (an empty list would mean "none")
	if raw, err = withAllowedTargets([]byte(`{"depth":1}`), nil); err != nil || strings.Contains(string(raw), "allowed_targets") {
		t.Fatalf("%s %v", raw, err)
	}
	for _, bad := range []string{"root@10.0.0.1", "A", "", "-x", "a b"} {
		if _, err := withAllowedTargets(nil, []string{bad}); err == nil {
			t.Errorf("%q is not the name of a target", bad)
		}
	}
	if _, err := withAllowedTargets(nil, []string{"a", "a"}); err == nil {
		t.Error("a destination twice")
	}
}

func TestTryTargetNeedsDeploy(t *testing.T) {
	err := runTry(context.Background(), io.Discard, tryOptions{dir: t.TempDir(), targets: []string{"production"}})
	if err == nil || !strings.Contains(err.Error(), "--target needs --deploy") {
		t.Fatalf("a target without a deploy would be ignored in silence: %v", err)
	}
}
