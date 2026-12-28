package deploy

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/dymmer-code/dymploy/internal/manifest"
	"github.com/dymmer-code/dymploy/internal/provider"
	"github.com/dymmer-code/dymploy/internal/runner"
)

// TargetResult is public execution metadata; no command output, credentials or host addresses.
type TargetResult struct {
	Name       string    `json:"name"`
	State      string    `json:"state"`
	ExitCode   int       `json:"exit_code"`
	StartedAt  time.Time `json:"started_at,omitzero"`
	FinishedAt time.Time `json:"finished_at,omitzero"`
}

type Outcome struct {
	ExitCode    int            `json:"exit_code"`
	Targets     []TargetResult `json:"targets"`
	ArtifactJob string         `json:"artifact_job,omitempty"`
}

// AuthorizeMany checks the entire list before a build or deployment can change anything.
func (d *Deployer) AuthorizeMany(def *manifest.Deploy, ev provider.Event) ([]Target, error) {
	var out []Target
	for _, name := range def.TargetNames() {
		one := *def
		one.Target = name
		one.Targets = nil
		t, err := d.AuthorizeDeploy(&one, ev)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// RunMany delivers one artifact. After any failure no new target starts; already running targets
// finish their own lifecycle. Reporting errors stop dispatch too, so progress is never silently lost.
func (d *Deployer) RunMany(ctx context.Context, r Request, targets []Target, report func(Outcome) error) (Outcome, error) {
	out := Outcome{Targets: make([]TargetResult, len(targets))}
	for i, t := range targets {
		out.Targets[i] = TargetResult{Name: t.Name, State: "skipped"}
	}
	var mu sync.Mutex
	var firstErr error
	next := 0
	failed := false
	emit := func() {
		if report != nil {
			snapshot := out
			snapshot.Targets = append([]TargetResult(nil), out.Targets...)
			if err := report(snapshot); err != nil {
				failed = true
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	emit()
	n := 1
	if r.Deploy.MaxParallel != nil {
		n = *r.Deploy.MaxParallel
	}
	n = min(n, len(targets))
	var wg sync.WaitGroup
	for k := 0; k < n; k++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				if failed || next == len(targets) || ctx.Err() != nil {
					mu.Unlock()
					return
				}
				i := next
				next++
				out.Targets[i].State = "running"
				out.Targets[i].StartedAt = time.Now().UTC()
				emit()
				stop := failed
				mu.Unlock()
				if stop {
					return
				}
				req := r
				req.Target = targets[i]
				req.NotFirst, req.NotLast = i > 0, i < len(targets)-1
				def := *r.Deploy
				def.Target = targets[i].Name
				def.Targets = nil
				req.Deploy = &def
				log := prefixedLog(r, targets[i].Name, len(targets) > 1)
				if log != nil {
					req.Log = log
				}
				var code int
				var err error
				if r.SecretsOnly {
					code, err = d.RunSecrets(ctx, SecretsRequest{Target: req.Target, Deploy: req.Deploy, Event: req.Event, JobID: req.JobID, Log: req.Log, Commit: req.Commit})
				} else {
					code, err = d.Run(ctx, req)
				}
				if log != nil {
					log.Close()
				}
				mu.Lock()
				result := &out.Targets[i]
				result.ExitCode = code
				result.FinishedAt = time.Now().UTC()
				result.State = "succeeded"
				if err != nil || code != 0 {
					result.State = "failed"
					failed = true
					if out.ExitCode == 0 {
						out.ExitCode = code
					}
					if err != nil && firstErr == nil {
						firstErr = err
					}
					if ctx.Err() != nil {
						result.State = "aborted"
					}
				}
				emit()
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	// A definition with a step for the last target is one deployment of all of them: if it did not get to the end, the
	// targets that were deployed are undone, last first (backlog dymploy #44). Definitions without one keep what each target
	// did, as before.
	if failed && !r.SecretsOnly && r.Deploy.HasRunLast() {
		d.undoDeployed(ctx, r, targets, &out, emit)
	}
	return out, firstErr
}

// prefixedLog gives a target its own reporter, with its name in front of every line, when there are several. nil otherwise.
func prefixedLog(r Request, name string, several bool) *runner.LineReporter {
	if !several {
		return nil
	}
	prefix := "[" + name + "] "
	return runner.NewLineReporter(func(s runner.Stream, line string) {
		switch s {
		case runner.Stdout:
			fmt.Fprintln(r.Log.Stdout(), prefix+line)
		case runner.Stderr:
			fmt.Fprintln(r.Log.Stderr(), prefix+line)
		default:
			r.Log.System(prefix + line)
		}
	})
}

// undoDeployed runs steps_undo on the targets that finished well, in reverse order, after the deployment as a whole failed.
// The artifact and the secrets file of those targets are gone (each target removes them when it finishes), so the steps get
// the variables of dymploy but not DYMPLOY_ARTIFACT or DYMPLOY_SECRETS_FILE; finally is not run again. A target that cannot
// be undone does not stop the others.
func (d *Deployer) undoDeployed(ctx context.Context, r Request, targets []Target, out *Outcome, emit func()) {
	failedTarget := ""
	for _, res := range out.Targets {
		if res.State == "failed" {
			failedTarget = res.Name
			break
		}
	}
	if len(r.Deploy.StepsUndo) == 0 {
		r.Log.System("the deployment did not get to the end, and deploy.steps_undo is empty: the targets already deployed stay as they are")
		return
	}
	r.Log.System("the deployment did not get to the end: the targets already deployed are undone, last first")
	for i := len(targets) - 1; i >= 0; i-- {
		if out.Targets[i].State != "succeeded" {
			continue
		}
		req := r
		req.Target = targets[i]
		log := prefixedLog(r, targets[i].Name, len(targets) > 1)
		if log != nil {
			req.Log = log
		}
		ok := d.undoTarget(ctx, req, failedTarget, out.ExitCode)
		if log != nil {
			log.Close()
		}
		if ok {
			out.Targets[i].State = "undone"
		} else {
			out.Targets[i].State = "undo_failed"
		}
		emit()
	}
}

// undoTarget connects again to a target that was deployed and runs deploy.steps_undo there. It says whether they all ran.
func (d *Deployer) undoTarget(ctx context.Context, r Request, failedTarget string, exitCode int) bool {
	log := r.Log
	conn, err := d.Remote.Dial(ctx, r.Target)
	if err != nil {
		log.System(fmt.Sprintf("could not connect to %s to undo it: %v", r.Target.Name, err))
		return false
	}
	defer conn.Close()
	env := r.baseEnv("")
	delete(env, "DYMPLOY_ARTIFACT")
	env["DYMPLOY_DEPLOY_STATUS"] = "failed"
	env["DYMPLOY_FAILED_PHASE"] = "deployment"
	env["DYMPLOY_FAILED_TARGET"] = failedTarget
	env["DYMPLOY_EXIT_CODE"] = strconv.Itoa(exitCode)
	env["DYMPLOY_UNDO_STATUS"] = "not_run"
	log.System("undoing the deployment of " + r.Target.Name + " (" + failedTarget + " did not get to the end)")
	return runLifecycleSteps(ctx, conn, r, "steps_undo", r.Deploy.StepsUndo, env, false)
}
