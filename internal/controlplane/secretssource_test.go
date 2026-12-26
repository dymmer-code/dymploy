package controlplane

import (
	"testing"

	"github.com/dymmer-code/dymploy/internal/job"
	"github.com/dymmer-code/dymploy/internal/provider"
)

func TestAWebhookRunCarriesTheSecretsSourcesOfItsApplication(t *testing.T) {
	s, _, snapshot := testService(t)
	a := snapshot.Applications[0]
	a.Targets = []Target{
		{Name: "web", SecretsRef: "web", SecretsSource: &SecretsSource{Project: "Shop", Environment: "prod", Deployment: "api"}},
		{Name: "static"},
	}
	snapshot.Applications = []Application{a}
	if err := s.Catalog.Update(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := s.Catalog.Accept(a.ID, a.Digest()); err != nil {
		t.Fatal(err)
	}
	origin, _ := s.Associate(provider.Event{Provider: "github", FullName: "acme/app", Ref: "refs/heads/main"})
	want := job.SecretsSource{Project: "Shop", Environment: "prod", Deployment: "api"}
	if origin == nil || len(origin.SecretsSources) != 1 || origin.SecretsSources["web"] != want {
		t.Fatalf("%+v", origin)
	}
}
