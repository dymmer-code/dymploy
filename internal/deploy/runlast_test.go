package deploy_test

import (
	"context"
	"strings"
	"testing"

	"github.com/dymmer-code/dymploy/internal/deploy"
	"github.com/dymmer-code/dymploy/internal/runner"
)

// Backlog dymploy #44: steps for the first or the last target only, and the undo of the targets already deployed when the
// last step does not run to the end.

func runMany(t *testing.T, f *fx, yaml string, names ...string) (deploy.Outcome, string) {
	t.Helper()
	def := definition(t, yaml)
	var logs []string
	rep := runner.NewLineReporter(func(_ runner.Stream, s string) { logs = append(logs, s) })
	defer rep.Close()
	ts := make([]deploy.Target, len(names))
	for i, n := range names {
		ts[i] = target()
		ts[i].Name = n
	}
	out, err := f.d.RunMany(context.Background(), deploy.Request{Deploy: def, Event: ev, JobID: "job", Record: f.rec, File: f.file, Log: rep}, ts, nil)
	if err != nil {
		t.Fatal(err)
	}
	return out, strings.Join(logs, "\n")
}

// ran lists "target:script" in the order the scripts ran, without the housekeeping of every deployment.
func ran(f *fx) []string {
	var out []string
	for _, r := range f.fake.Runs {
		if strings.HasPrefix(r.Script, "sha256sum") || strings.HasPrefix(r.Script, "rm -f") {
			continue
		}
		out = append(out, r.Env["DYMPLOY_TARGET"]+":"+r.Script)
	}
	return out
}

func join(s []string) string { return strings.Join(s, " ") }

func TestFirstAndLastStepsRunOnTheirTargetsOnly(t *testing.T) {
	f := newFx(t)
	out, _ := runMany(t, f, "deploy:\n  targets: [a, b, c]\n  steps:\n    - {run_first: init}\n    - {run: install}\n    - {run_last: migrate}\n", "a", "b", "c")
	if out.ExitCode != 0 {
		t.Fatalf("%+v", out)
	}
	if got, want := join(ran(f)), "a:init a:install b:install c:install c:migrate"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestALastStepOfAfterRunsOnceWhenEveryTargetIsDone(t *testing.T) {
	f := newFx(t)
	out, _ := runMany(t, f, "deploy:\n  targets: [a, b]\n  steps: [{run: install}]\n  after:\n    steps:\n      - {run: notify}\n      - {run_last: migrate}\n", "a", "b")
	if out.ExitCode != 0 {
		t.Fatalf("%+v", out)
	}
	if got, want := join(ran(f)), "a:install a:notify b:install b:notify b:migrate"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestWithOneTargetTheFirstAndTheLastAreTheSame(t *testing.T) {
	f := newFx(t)
	out, _ := runMany(t, f, "deploy:\n  targets: [a]\n  steps:\n    - {run_first: init}\n    - {run_last: migrate}\n", "a")
	if out.ExitCode != 0 || join(ran(f)) != "a:init a:migrate" {
		t.Fatalf("%+v %v", out, ran(f))
	}
}

const undoDef = "deploy:\n  targets: [a, b, c]\n  steps: [{run: install}]\n  after:\n    steps:\n      - {run_last: migrate}\n  steps_undo: [{run: back}]\n"

func TestWhenTheLastStepFailsEveryTargetIsUndoneLastFirst(t *testing.T) {
	f := newFx(t)
	f.fake.Handle = func(s string) (int, string, bool) { return map[bool]int{true: 1, false: 0}[s == "migrate"], "", false }
	out, logs := runMany(t, f, undoDef, "a", "b", "c")
	if out.ExitCode != deploy.ExitAfter {
		t.Fatalf("%+v", out)
	}
	if got, want := join(ran(f)), "a:install b:install c:install c:migrate c:back b:back a:back"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	states := []string{out.Targets[0].State, out.Targets[1].State, out.Targets[2].State}
	if join(states) != "undone undone failed" {
		t.Fatalf("%v", states)
	}
	// What a late undo has: the variables of dymploy but not the artifact, which each target removed when it finished.
	for _, r := range f.fake.Runs {
		if r.Script == "back" && r.Env["DYMPLOY_TARGET"] != "c" {
			if _, ok := r.Env["DYMPLOY_ARTIFACT"]; ok {
				t.Fatal("a late undo has no artifact")
			}
			if r.Env["DYMPLOY_FAILED_PHASE"] != "deployment" || r.Env["DYMPLOY_FAILED_TARGET"] != "c" || r.Env["DYMPLOY_DEPLOY_STATUS"] != "failed" {
				t.Fatalf("%v", r.Env)
			}
		}
	}
	if !strings.Contains(logs, "undone") && !strings.Contains(logs, "undoing") {
		t.Fatal(logs)
	}
}

func TestWhenAnEarlierTargetFailsTheOnesBeforeItAreUndoneAndTheLastIsNeverReached(t *testing.T) {
	f := newFx(t)
	calls := 0
	f.fake.Handle = func(s string) (int, string, bool) {
		if s == "install" {
			calls++
			if calls == 2 {
				return 1, "", false
			}
		}
		return 0, "", false
	}
	out, _ := runMany(t, f, undoDef, "a", "b", "c")
	if got, want := join(ran(f)), "a:install b:install b:back a:back"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if join([]string{out.Targets[0].State, out.Targets[1].State, out.Targets[2].State}) != "undone failed skipped" {
		t.Fatalf("%+v", out.Targets)
	}
}

func TestWithoutALastStepNothingIsUndoneAfterwards(t *testing.T) {
	f := newFx(t)
	calls := 0
	f.fake.Handle = func(s string) (int, string, bool) {
		if s == "install" {
			calls++
			if calls == 2 {
				return 1, "", false
			}
		}
		return 0, "", false
	}
	out, _ := runMany(t, f, "deploy:\n  targets: [a, b, c]\n  steps: [{run: install}]\n  steps_undo: [{run: back}]\n", "a", "b", "c")
	if got, want := join(ran(f)), "a:install b:install b:back"; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
	if out.Targets[0].State != "succeeded" {
		t.Fatalf("a definition without run_last keeps what each target did: %+v", out.Targets)
	}
}

func TestWithALastStepAndNoStepsUndoTheDeployedTargetsStayAndTheLogSaysSo(t *testing.T) {
	f := newFx(t)
	f.fake.Handle = func(s string) (int, string, bool) { return map[bool]int{true: 1, false: 0}[s == "migrate"], "", false }
	out, logs := runMany(t, f, "deploy:\n  targets: [a, b]\n  steps: [{run: install}]\n  after:\n    steps: [{run_last: migrate}]\n", "a", "b")
	if out.Targets[0].State != "succeeded" || !strings.Contains(logs, "steps_undo is empty") {
		t.Fatalf("%+v\n%s", out.Targets, logs)
	}
}

func TestAnAbortedDeploymentUndoesNothing(t *testing.T) {
	f := newFx(t)
	def := definition(t, undoDef)
	ctx, cancel := context.WithCancel(context.Background())
	f.fake.Handle = func(s string) (int, string, bool) {
		if s == "migrate" {
			cancel()
		}
		return 0, "", false
	}
	rep := runner.NewLineReporter(func(runner.Stream, string) {})
	defer rep.Close()
	ts := []deploy.Target{target(), target(), target()}
	for i, n := range []string{"a", "b", "c"} {
		ts[i].Name = n
	}
	_, _ = f.d.RunMany(ctx, deploy.Request{Deploy: def, Event: ev, JobID: "job", Record: f.rec, File: f.file, Log: rep}, ts, nil)
	for _, s := range ran(f) {
		if strings.HasSuffix(s, ":back") && !strings.HasPrefix(s, "c:") {
			t.Fatalf("a stop undoes nothing: %v", ran(f))
		}
	}
}
