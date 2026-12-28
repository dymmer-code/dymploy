package queue

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dymmer-code/dymploy/internal/job"
	"github.com/dymmer-code/dymploy/internal/runner"
)

// committing returns a runner that passes the point of no return of the jobs named in commit, says so
// on passed, and then holds until release or its cancellation.
func committing(commit func(runner.Task) bool, passed chan error, release <-chan struct{}) func(context.Context, runner.Task) (runner.Result, error) {
	return func(ctx context.Context, t runner.Task) (runner.Result, error) {
		if commit(t) {
			passed <- t.Commit()
		}
		select {
		case <-release:
			return runner.Result{}, nil
		case <-ctx.Done():
			return runner.Result{}, ctx.Err()
		}
	}
}

func inGroup(name, group string) Request { return Request{Name: name, Kind: "fake", Group: group} }

func (e *env) send(t *testing.T, r Request) job.Job {
	t.Helper()
	j, err := e.m.Submit(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func never(runner.Task) bool { return false }

func TestTheLatestJobCancelsTheOneRunningBeforeItsPointOfNoReturn(t *testing.T) {
	release := make(chan struct{})
	e := newEnv(t, Config{MaxConcurrent: 1}, committing(never, nil, release)) // coalesce is the default
	e.start(t)
	old := e.send(t, inGroup("repo", "main"))
	e.waitStarted(t)
	newest := e.send(t, inGroup("repo", "main"))
	gone := e.waitState(t, old.ID, job.Aborted)
	if !strings.Contains(gone.StopReason, "superseded by "+string(newest.ID)) {
		t.Fatalf("reason: %q", gone.StopReason)
	}
	e.waitStarted(t)
	close(release)
	e.waitState(t, newest.ID, job.Succeeded)
}

func TestAJobPastItsPointOfNoReturnIsNeitherSupersededNorAborted(t *testing.T) {
	passed, release := make(chan error, 4), make(chan struct{})
	e := newEnv(t, Config{MaxConcurrent: 1}, committing(func(runner.Task) bool { return true }, passed, release))
	e.start(t)
	first := e.send(t, inGroup("repo", "main"))
	if err := <-passed; err != nil {
		t.Fatal(err)
	}
	middle := e.send(t, inGroup("repo", "main"))
	last := e.send(t, inGroup("repo", "main"))
	e.waitState(t, middle.ID, job.Aborted) // the waiting ones still collapse into the latest
	if err := e.m.Abort(context.Background(), first.ID, "by hand"); !errors.Is(err, ErrCommitted) {
		t.Fatalf("abort: %v", err)
	}
	e.m.Halt("stop") // a stop of dymploy lets it end too
	got := e.waitState(t, first.ID, job.Running)
	if got.NoReturnAt.IsZero() || !got.StopRequestedAt.IsZero() {
		t.Fatalf("%+v", got)
	}
	close(release)
	e.waitState(t, first.ID, job.Succeeded)
	e.waitState(t, last.ID, job.Queued) // halted: it resumes at the next start
}

func TestOtherBranchesAndOtherKindsAreNotSuperseded(t *testing.T) {
	release := make(chan struct{})
	e := newEnv(t, Config{MaxConcurrent: 1}, committing(never, nil, release))
	e.start(t)
	running := e.send(t, inGroup("repo", "develop"))
	e.waitStarted(t)
	production := e.send(t, inGroup("repo", "master"))
	e.send(t, inGroup("repo", "develop")) // supersedes the running develop only
	e.waitState(t, running.ID, job.Aborted)
	e.waitState(t, production.ID, job.Running)
	close(release)
	e.waitState(t, production.ID, job.Succeeded)
}

func TestAStoppedJobCannotPassItsPointOfNoReturn(t *testing.T) {
	stopped, result := make(chan struct{}), make(chan error, 1)
	e := newEnv(t, Config{MaxConcurrent: 1}, func(ctx context.Context, t runner.Task) (runner.Result, error) {
		<-stopped
		result <- t.Commit()
		return runner.Result{}, ctx.Err()
	})
	e.start(t)
	j := e.submit(t, "repo")
	e.waitStarted(t)
	if err := e.m.Abort(context.Background(), j.ID, "by hand"); err != nil {
		t.Fatal(err)
	}
	close(stopped)
	if err := <-result; err == nil {
		t.Fatal("a stopped job was let through")
	}
	e.waitState(t, j.ID, job.Aborted)
}

func TestQueuePolicyStillRunsEveryJobAndARetryKeepsItsGroup(t *testing.T) {
	release := make(chan struct{})
	e := newEnv(t, Config{MaxConcurrent: 1, OnBusy: Queue}, committing(never, nil, release))
	e.start(t)
	a := e.send(t, inGroup("repo", "main"))
	e.waitStarted(t)
	b := e.send(t, inGroup("repo", "main"))
	close(release)
	e.waitState(t, a.ID, job.Succeeded)
	e.waitState(t, b.ID, job.Succeeded)
	again, err := e.m.Retry(context.Background(), a.ID)
	if err != nil || again.Group != "main" {
		t.Fatalf("%v %q", err, again.Group)
	}
}
