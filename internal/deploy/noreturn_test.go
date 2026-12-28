package deploy_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dymmer-code/dymploy/internal/deploy"
	"github.com/dymmer-code/dymploy/internal/runner"
)

const marked = `deploy:
  target: production
  steps:
    - {name: prepare, run: "prepare it"}
    - {name: migrate, run: "migrate it", no_return: true}
    - {name: start, run: "start it"}
`

// ranBefore runs a definition and returns the scripts that had run when the deployment committed.
func (f *fx) commitAt(yaml string, refuse error) (before string, calls, code int, err error) {
	rep := runner.NewLineReporter(func(runner.Stream, string) {})
	defer rep.Close()
	code, err = f.d.Run(context.Background(), deploy.Request{Target: target(), Deploy: definition(f.t, yaml), Event: ev, JobID: "job/1",
		Record: f.rec, File: f.file, Log: rep, Commit: func() error {
			calls++
			before = strings.Join(f.fake.Scripts(), "|")
			return refuse
		}})
	return before, calls, code, err
}

func TestThePointOfNoReturnIsTheMarkedStepOrElseTheFirst(t *testing.T) {
	for yaml, want := range map[string]string{marked: "prepare it", simple: ""} {
		before, calls, code, err := newFx(t).commitAt(yaml, nil)
		if err != nil || code != 0 || calls != 1 || before != want {
			t.Fatalf("before=%q calls=%d code=%d err=%v", before, calls, code, err)
		}
	}
}

func TestNothingRunsFromThePointOfNoReturnOnIfItIsRefused(t *testing.T) {
	f := newFx(t)
	_, _, _, err := f.commitAt(marked, errors.New("stopped"))
	if err == nil || strings.Join(f.fake.Scripts(), "|") != "prepare it" {
		t.Fatalf("err=%v scripts=%v", err, f.fake.Scripts())
	}
}
