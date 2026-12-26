package intake

import (
	"context"
	"strings"
	"testing"

	"github.com/dymmer-code/dymploy/internal/job"
)

func TestTheSecretsSourcesGoToTheRunnerParameters(t *testing.T) {
	s := &submitter{}
	origin := job.Origin{SecretsSources: map[string]job.SecretsSource{"web": {Project: "Shop", Environment: "prod"}}}
	if _, err := New(s, "docker", nil).SubmitScoped(context.Background(), ev, origin, []string{"web"}); err != nil {
		t.Fatal(err)
	}
	if want := `"secrets_sources":{"web":{"project":"Shop","environment":"prod"}}`; !strings.Contains(string(s.got.Params), want) {
		t.Fatalf("%s", s.got.Params)
	}
}
