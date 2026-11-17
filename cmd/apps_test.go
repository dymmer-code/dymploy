package cmd

import (
	"context"
	"github.com/dymmer-code/dymploy/internal/config"
	"github.com/dymmer-code/dymploy/internal/controlplane"
	"os"
	"strings"
	"testing"
)

func TestAppsCLIReviewAcceptAndRevoke(t *testing.T) {
	path := writeConfig(t, tmpDir(t))
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString("runner:\n  kind: docker\ncontrol_plane:\n  url: wss://dymmer.test/builders/websocket\n  builder_id: builder\n  token_file: /etc/dymploy/token\n")
	file.Close()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cat := appCatalog(cfg)
	a := controlplane.Application{ID: "app", OwnerID: "owner", ProjectID: "project", Repository: controlplane.Repository{Provider: "github", Owner: "acme", Name: "app"}}
	if err := cat.Update(controlplane.Snapshot{SchemaVersion: 1, BuilderID: "builder", Applications: []controlplane.Application{a}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	out, _, err := run(t, ctx, "apps", "list", "--config", path)
	if err != nil || !strings.Contains(out, a.Digest()) {
		t.Fatal(out, err)
	}
	if _, _, err := run(t, ctx, "apps", "accept", "app", "--repository", "github/acme/other", "--config", path); err == nil {
		t.Fatal("a different repository accepted")
	}
	if _, _, err := run(t, ctx, "apps", "accept", "app", "--repository", "github/acme/app", "--config", path); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Accepted("app"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, ctx, "apps", "revoke", "app", "--config", path); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Accepted("app"); err == nil {
		t.Fatal("not revoked")
	}
	// without a digest it asks: no answer or "n" leaves it pending, "y" accepts what it showed
	if _, _, err := run(t, ctx, "apps", "accept", "app", "--config", path); err == nil {
		t.Fatal("accepted without an answer")
	}
	if _, err := cat.Accepted("app"); err == nil {
		t.Fatal("accepted without an answer")
	}
	if _, _, err := runWithInput(t, ctx, "n\n", "apps", "accept", "app", "--config", path); err == nil {
		t.Fatal("accepted after a no")
	}
	out, _, err = runWithInput(t, ctx, "y\n", "apps", "accept", "app", "--config", path)
	if err != nil || !strings.Contains(out, "acme/app") {
		t.Fatal(out, err)
	}
	if _, err := cat.Accepted("app"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, ctx, "apps", "revoke", "app", "--config", path); err != nil {
		t.Fatal(err)
	}
	if _, err := cat.Accepted("app"); err == nil {
		t.Fatal("not revoked")
	}
	if _, _, err := run(t, ctx, "apps", "accept", "missing", "--repository", "github/acme/app", "--config", path); err == nil {
		t.Fatal("missing accepted")
	}
	a.Targets = []controlplane.Target{{Name: "unconfigured"}}
	if err := cat.Update(controlplane.Snapshot{SchemaVersion: 1, BuilderID: "builder", Applications: []controlplane.Application{a}}); err != nil {
		t.Fatal(err)
	}
	out, _, err = run(t, ctx, "apps", "list", "--config", path)
	if err != nil || !strings.Contains(out, "differs from the local catalogue") {
		t.Fatal(out, err)
	}
	if _, _, err := run(t, ctx, "apps", "accept", "app", "--repository", "github/acme/app", "--target", "unconfigured", "--config", path); err == nil {
		t.Fatal("unconfigured target accepted")
	}
	disabled := writeConfig(t, tmpDir(t))
	if _, _, err := run(t, ctx, "apps", "list", "--config", disabled); err == nil {
		t.Fatal("disabled")
	}
}

func TestAppsCLIReportsAnUnreadableConfiguration(t *testing.T) {
	if _, _, err := run(t, context.Background(), "apps", "list", "--config", tmpDir(t)+"/missing.yaml"); err == nil {
		t.Fatal("missing configuration accepted")
	}
}

func TestAcceptanceAsksAboutEachElementAndEveryAnswerMustBeYes(t *testing.T) {
	a := controlplane.Application{ID: "app", Environment: "prod",
		Repository: controlplane.Repository{Provider: "github", Owner: "acme", Name: "app", Branches: []string{"main"}},
		Targets:    []controlplane.Target{{Name: "rowan-app", User: "deploy-app", Host: "10.0.0.5", Port: 22, SecretsRef: "rowan-app"}}}
	items := acceptanceItems(a)
	if len(items) != 4 {
		t.Fatal(items)
	}
	for _, want := range []string{"github/acme/app", "main", "prod", "rowan-app (deploy-app@10.0.0.5:22)"} {
		if !strings.Contains(strings.Join(items, "\n"), want) {
			t.Fatal(want, items)
		}
	}
}

func TestAnExpectationMustStateEveryElementExactly(t *testing.T) {
	a := controlplane.Application{ID: "app", Environment: "prod",
		Repository: controlplane.Repository{Provider: "github", Owner: "acme", Name: "app", Branches: []string{"main", "release"}},
		Targets:    []controlplane.Target{{Name: "rowan-app"}}}
	ok := expectation{repository: "github/acme/app", branches: []string{"release", "main"}, environment: "prod", targets: []string{"rowan-app"}}
	if err := ok.matches(a); err != nil {
		t.Fatal(err)
	}
	for name, e := range map[string]expectation{
		"missing branch":    {repository: ok.repository, branches: []string{"main"}, environment: "prod", targets: ok.targets},
		"extra tag":         {repository: ok.repository, branches: ok.branches, tags: []string{"v1"}, environment: "prod", targets: ok.targets},
		"no environment":    {repository: ok.repository, branches: ok.branches, targets: ok.targets},
		"other destination": {repository: ok.repository, branches: ok.branches, environment: "prod", targets: []string{"other"}},
		"no repository":     {branches: ok.branches, environment: "prod", targets: ok.targets},
	} {
		if err := e.matches(a); err == nil {
			t.Fatal(name, "accepted")
		}
	}
}

func TestTheReviewSaysWhoseSecretsAreRead(t *testing.T) {
	a := controlplane.Application{ID: "a", Repository: controlplane.Repository{Provider: "github", Owner: "acme", Name: "shop", Branches: []string{"main"}},
		Targets: []controlplane.Target{{Name: "prod", User: "deploy", Host: "10.0.0.7", SecretsRef: "vault",
			SecretsSource: &controlplane.SecretsSource{Project: "My Shop", Environment: "prod", Deployment: "web"}}}}
	items := strings.Join(acceptanceItems(a), "\n")
	if !strings.Contains(items, "reading its secrets of the project My Shop, environment prod, deployment web") {
		t.Fatal(items)
	}
	a.Targets[0].SecretsSource = nil
	if items = strings.Join(acceptanceItems(a), "\n"); !strings.Contains(items, "reading its secrets") || strings.Contains(items, "project") {
		t.Fatal(items)
	}
}
