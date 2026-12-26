package docker_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dymmer-code/dymploy/internal/deploy"
	"github.com/dymmer-code/dymploy/internal/deploy/deploytest"
	"github.com/dymmer-code/dymploy/internal/provider"
	"github.com/dymmer-code/dymploy/internal/runner"
	"github.com/dymmer-code/dymploy/internal/runner/docker"
	"github.com/dymmer-code/dymploy/internal/runner/docker/dockertest"
	"github.com/dymmer-code/dymploy/internal/webhook"
)

type specRecorder struct{ spec deploy.SecretsSpec }

func (s *specRecorder) Fetch(_ context.Context, spec deploy.SecretsSpec) ([]byte, error) {
	s.spec = spec
	return []byte("A=b\n"), nil
}

// The application says whose secrets each of its destinations is given; the command must be asked for those.
func TestTheSecretsSourceOfTheApplicationReachesTheSecretsCommand(t *testing.T) {
	for name, tc := range map[string]struct {
		params               string
		project, environment string
	}{
		"the application says":      {`{"allowed_targets":["production"],"secrets_sources":{"production":{"project":"Shop","environment":"prod","deployment":"web"}}}`, "Shop", "prod"},
		"the application is silent": {`{"allowed_targets":["production"]}`, "Local", "dev"},
	} {
		t.Run(name, func(t *testing.T) {
			src := &specRecorder{}
			local := &deploy.SecretsSpec{Command: []string{"/bin/source"}, Project: "Local", Environment: "dev"}
			r := secretsRig(t, &deploytest.Fake{}, src, local, []webhook.Rule{{Provider: "github", Owner: "acme", Repositories: []string{"app"}, Branches: []string{"main"}}})
			r.params = tc.params
			if res, err := r.do(context.Background()); err != nil || res.ExitCode != 0 {
				t.Fatalf("%+v %v\n%s", res, err, r.log())
			}
			if src.spec.Project != tc.project || src.spec.Environment != tc.environment {
				t.Fatalf("asked for %+v", src.spec)
			}
			if local.Project != "Local" {
				t.Fatal("the configured target was changed")
			}
		})
	}
}

func secretsRig(t *testing.T, remote *deploytest.Fake, src deploy.SecretFetcher, spec *deploy.SecretsSpec, rules []webhook.Rule) *rig {
	t.Helper()
	r := newRig(t, strings.Replace(withDeploy, "  target: production\n", "  secrets: true\n", 1))
	ts := deploy.NewTargets()
	ts.Set(map[string]deploy.Target{"production": {Name: "production", Host: "h", User: "deploy", Allow: webhook.Policy{Rules: rules}, Secrets: spec}})
	run, err := docker.New(docker.Config{
		Engine: r.eng, ArtifactsDir: r.arts, CacheDir: r.cache, User: "505:20", StopGrace: time.Second,
		Deployer: &deploy.Deployer{Remote: remote, Targets: ts, Secrets: src},
		Source: func(_ context.Context, _ runner.Task) (string, func(), provider.Event, error) {
			return r.repo, func() {}, provider.Event{Provider: "github", Owner: "acme", Repo: "app", Commit: commit, Branch: "main"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.run = run
	r.eng.Script = func(docker.ContainerSpec) dockertest.Behavior {
		return dockertest.Behavior{Effect: writeOut("out/app")}
	}
	return r
}
