package controlplane

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dymmer-code/dymploy/internal/job"
	"github.com/dymmer-code/dymploy/internal/provider"
)

// The build params of an application (backlog dymploy #42): names and defaults come with its definition; a person
// accepts the NAMES (they are in the digest), never the values.

func withParams(a Application, params ...BuildParam) Application {
	a.BuildParams = params
	return a
}

func TestBuildParamNamesAreInTheDigestButValuesAreNot(t *testing.T) {
	base := withParams(Application{ID: "a"}, BuildParam{Name: "VITE_API_URL", Default: "https://dev.example"})

	changedValue := withParams(Application{ID: "a"}, BuildParam{Name: "VITE_API_URL", Default: "https://other.example"})
	if base.Digest() != changedValue.Digest() {
		t.Fatal("a new default value must not ask for a new acceptance")
	}
	if withParams(Application{ID: "a"}, BuildParam{Name: "VITE_API_URL"}).Digest() != base.Digest() {
		t.Fatal("having or not a default must not change the digest")
	}
	renamed := withParams(Application{ID: "a"}, BuildParam{Name: "VITE_URL", Default: "https://dev.example"})
	added := base
	added.BuildParams = append(slices.Clone(base.BuildParams), BuildParam{Name: "MIGRATE"})
	for name, other := range map[string]Application{"renamed": renamed, "added": added, "removed": {ID: "a"}} {
		if other.Digest() == base.Digest() {
			t.Fatalf("%s: the names of the params are what a person accepts", name)
		}
	}
}

func TestBuildParamsAreValidated(t *testing.T) {
	ok := withParams(Application{}, BuildParam{Name: "VITE_API_URL", Default: "x"}, BuildParam{Name: "_private1"}, BuildParam{Name: "MIGRATE"})
	if err := ok.ValidateBuildParams(); err != nil {
		t.Fatal(err)
	}
	if err := (Application{}).ValidateBuildParams(); err != nil {
		t.Fatal("an application with no params is valid:", err)
	}
	tooMany := Application{}
	for i := 0; i <= MaxBuildParams; i++ {
		tooMany.BuildParams = append(tooMany.BuildParams, BuildParam{Name: "P" + strings.Repeat("X", i+1)})
	}
	bad := map[string]Application{
		"empty name":      withParams(Application{}, BuildParam{Name: ""}),
		"starts a digit":  withParams(Application{}, BuildParam{Name: "1A"}),
		"has a dash":      withParams(Application{}, BuildParam{Name: "A-B"}),
		"has a space":     withParams(Application{}, BuildParam{Name: "A B"}),
		"has an equals":   withParams(Application{}, BuildParam{Name: "A=B"}),
		"reserved prefix": withParams(Application{}, BuildParam{Name: "DYMPLOY_COMMIT"}),
		"reserved, other": withParams(Application{}, BuildParam{Name: "DYMPLOY_MIGRATE"}),
		"reserved, case":  withParams(Application{}, BuildParam{Name: "dymploy_x"}),
		"duplicated":      withParams(Application{}, BuildParam{Name: "A"}, BuildParam{Name: "A"}),
		"huge default":    withParams(Application{}, BuildParam{Name: "A", Default: strings.Repeat("x", MaxBuildParamValue+1)}),
		"too many":        tooMany,
	}
	for name, a := range bad {
		if err := a.ValidateBuildParams(); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
}

func paramService(t *testing.T) (*Service, Application) {
	t.Helper()
	s, _, snapshot := testService(t)
	a := withParams(snapshot.Applications[0],
		BuildParam{Name: "VITE_API_URL", Default: "https://dev.example"},
		BuildParam{Name: "MIGRATE"},
	)
	snapshot.Applications = []Application{a}
	if err := s.Catalog.Update(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := s.Catalog.Accept(a.ID, a.Digest()); err != nil {
		t.Fatal(err)
	}
	return s, a
}

func TestEnqueueTakesTheGivenValuesAndFallsBackToDefaults(t *testing.T) {
	s, _ := paramService(t)
	var got job.Origin
	s.Enqueue = func(_ context.Context, _ Application, o job.Origin) (job.Job, error) {
		got = o
		return job.Job{ID: "queued", Origin: &o}, nil
	}
	cmd := Command{App: "app-a", Action: "enqueue", RequestID: "request-123", Ref: "refs/heads/main",
		Params: map[string]string{"MIGRATE": "no"}}
	if r := s.Handle(context.Background(), cmd); r.Error != "" {
		t.Fatal(r)
	}
	want := map[string]string{"VITE_API_URL": "https://dev.example", "MIGRATE": "no"}
	if len(got.ParamValues) != len(want) || got.ParamValues["VITE_API_URL"] != want["VITE_API_URL"] || got.ParamValues["MIGRATE"] != "no" {
		t.Fatalf("values: %v", got.ParamValues)
	}
	if strings.Join(got.ParamNames, ",") != "MIGRATE,VITE_API_URL" {
		t.Fatalf("the history keeps the names, sorted: %v", got.ParamNames)
	}
}

func TestEnqueueRefusesWhatTheApplicationDoesNotDeclare(t *testing.T) {
	s, _ := paramService(t)
	called := false
	s.Enqueue = func(context.Context, Application, job.Origin) (job.Job, error) { called = true; return job.Job{}, nil }
	base := Command{App: "app-a", Action: "enqueue", RequestID: "request-123", Ref: "refs/heads/main"}
	for name, params := range map[string]map[string]string{
		"a new name":       {"NODE_OPTIONS": "--require /x"},
		"a reserved name":  {"DYMPLOY_COMMIT": "abc"},
		"a huge value":     {"MIGRATE": strings.Repeat("x", MaxBuildParamValue+1)},
		"declared + extra": {"MIGRATE": "no", "OTHER": "1"},
	} {
		c := base
		c.Params = params
		if r := s.Handle(context.Background(), c); r.Error == "" {
			t.Fatalf("%s accepted", name)
		}
	}
	if called {
		t.Fatal("a refused request was enqueued")
	}
}

func TestEnqueueRefusesAnApplicationWithAnInvalidParam(t *testing.T) {
	s, a := paramService(t)
	bad := withParams(a, BuildParam{Name: "DYMPLOY_COMMIT"})
	snapshot := Snapshot{SchemaVersion: 1, BuilderID: "builder-a", Applications: []Application{bad}}
	if err := s.Catalog.Update(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := s.Catalog.Accept(bad.ID, bad.Digest()); err != nil {
		t.Fatal(err)
	}
	s.Enqueue = func(context.Context, Application, job.Origin) (job.Job, error) {
		t.Fatal("an invalid definition was enqueued")
		return job.Job{}, nil
	}
	if r := s.Handle(context.Background(), Command{App: "app-a", Action: "enqueue", RequestID: "request-123", Ref: "refs/heads/main"}); r.Error == "" {
		t.Fatal("accepted")
	}
	ev := provider.Event{Provider: "github", FullName: "acme/app", Ref: "refs/heads/main", DeliveryID: "d"}
	if origin, _ := s.Associate(ev); origin != nil {
		t.Fatal("a webhook was associated with an invalid definition")
	}
}

func TestWebhookUsesTheDefaultsOrEmptyValues(t *testing.T) {
	s, _ := paramService(t)
	ev := provider.Event{Provider: "github", FullName: "acme/app", Ref: "refs/heads/main", DeliveryID: "delivery"}
	origin, _ := s.Associate(ev)
	if origin == nil {
		t.Fatal("no association")
	}
	v, ok := origin.ParamValues["MIGRATE"]
	if !ok || v != "" {
		t.Fatalf("a param with no default is sent empty: %q %v", v, ok)
	}
	if origin.ParamValues["VITE_API_URL"] != "https://dev.example" {
		t.Fatalf("defaults: %v", origin.ParamValues)
	}
}

func TestTheRecordOfAJobNeverCarriesTheValues(t *testing.T) {
	o := job.Origin{App: "a", ParamNames: []string{"MIGRATE"}, ParamValues: map[string]string{"MIGRATE": "super-visible-value"}}
	raw, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "super-visible-value") || !strings.Contains(string(raw), `"params":["MIGRATE"]`) {
		t.Fatalf("origin: %s", raw)
	}
	var back job.Origin
	if err := json.Unmarshal(raw, &back); err != nil || back.ParamValues != nil {
		t.Fatalf("values must not come back from the store: %+v %v", back, err)
	}
}

// Whose secrets a target reads is what a person accepts (backlog dymploy #456); an app that does not say keeps the digest it had.
func TestTheSourceOfTheSecretsIsInTheDigest(t *testing.T) {
	with := func(src *SecretsSource) Application {
		return Application{ID: "a", Targets: []Target{{Name: "prod", SecretsRef: "vault", SecretsSource: src}}}
	}
	base := with(&SecretsSource{Project: "shop", Environment: "prod"})
	for name, other := range map[string]Application{
		"other project":    with(&SecretsSource{Project: "blog", Environment: "prod"}),
		"other env":        with(&SecretsSource{Project: "shop", Environment: "dev"}),
		"a deployment":     with(&SecretsSource{Project: "shop", Environment: "prod", Deployment: "web"}),
		"none (as it was)": with(nil),
	} {
		if other.Digest() == base.Digest() {
			t.Fatalf("%s: reading other secrets is not what was accepted", name)
		}
	}
	if with(&SecretsSource{Project: "shop", Environment: "prod"}).Digest() != base.Digest() {
		t.Fatal("the same source is the same digest")
	}
	if got := with(nil).Digest(); got != (Application{ID: "a", Targets: []Target{{Name: "prod", SecretsRef: "vault"}}}).Digest() {
		t.Fatal("an app without a source must keep the digest it had")
	}
}
