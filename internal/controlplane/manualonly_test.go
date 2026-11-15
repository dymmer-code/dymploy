package controlplane

import (
	"context"
	"testing"

	"github.com/dymmer-code/dymploy/internal/job"
	"github.com/dymmer-code/dymploy/internal/provider"
)

// Backlog dymploy #43: an application can be manual-only. A webhook does not start it, a person does.

var manualEvent = provider.Event{Provider: "github", FullName: "acme/app", Ref: "refs/heads/main", DeliveryID: "d1"}

// manualService accepts the application of testService marked as manual-only, plus any others given.
func manualService(t *testing.T, others ...Application) (*Service, Application) {
	t.Helper()
	s, _, snapshot := testService(t)
	a := snapshot.Applications[0]
	a.ManualOnly = true
	snapshot.Applications = append([]Application{a}, others...)
	if err := s.Catalog.Update(snapshot); err != nil {
		t.Fatal(err)
	}
	for _, x := range snapshot.Applications {
		if err := s.Catalog.Accept(x.ID, x.Digest()); err != nil {
			t.Fatal(err)
		}
	}
	return s, a
}

func sibling(id string) Application {
	return Application{ID: id, ProjectID: "project", OwnerID: "owner", Repository: Repository{Provider: "github", Owner: "acme", Name: "app", Branches: []string{"main"}}}
}

func TestManualOnlyIsPartOfWhatAPersonAccepts(t *testing.T) {
	a := Application{ID: "a"}
	m := a
	m.ManualOnly = true
	if a.Digest() == m.Digest() {
		t.Fatal("switching it must ask for a new acceptance")
	}
}

func TestAWebhookDoesNotStartAManualOnlyApplicationAndIsIgnored(t *testing.T) {
	s, _ := manualService(t)
	if origin, _ := s.Associate(manualEvent); origin != nil {
		t.Fatalf("associated: %+v", origin)
	}
	if !s.ManualOnly(manualEvent) {
		t.Fatal("the only application that matches is manual-only: the event is ignored")
	}
}

func TestAnApplicationThatWantsWebhooksIsNotHeldBackByAManualOneOfTheSameRepository(t *testing.T) {
	s, _ := manualService(t, sibling("app-b"))
	origin, _ := s.Associate(manualEvent)
	if origin == nil || origin.App != "app-b" || origin.Trigger != "webhook" {
		t.Fatalf("the manual one does not count for the ambiguity: %+v", origin)
	}
	if s.ManualOnly(manualEvent) {
		t.Fatal("an application wants this event")
	}
}

func TestWithNoApplicationMatchingTheEventIsNotManualOnly(t *testing.T) {
	s, _ := manualService(t)
	other := manualEvent
	other.Ref = "refs/heads/develop"
	if s.ManualOnly(other) {
		t.Fatal("no application matches that ref: the policy decides, as before")
	}
	other = manualEvent
	other.FullName = "acme/elsewhere"
	if s.ManualOnly(other) {
		t.Fatal("another repository")
	}
}

func TestAPersonCanStillStartAManualOnlyApplication(t *testing.T) {
	s, a := manualService(t)
	var got job.Origin
	s.Enqueue = func(_ context.Context, _ Application, o job.Origin) (job.Job, error) {
		got = o
		return job.Job{ID: "queued", Origin: &o}, nil
	}
	cmd := Command{App: a.ID, Action: "enqueue", RequestID: "request-123", Ref: "refs/heads/main"}
	if r := s.Handle(context.Background(), cmd); r.Error != "" {
		t.Fatal(r)
	}
	if got.App != a.ID || got.Trigger == "webhook" {
		t.Fatalf("started by a person, not by a webhook: %+v", got)
	}
}
