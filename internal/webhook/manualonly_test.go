package webhook

import "testing"

// Backlog dymploy #43: a rule with webhook: false is for jobs started by hand. An event that only such rules allow is
// ignored by a webhook, and a person starting it by hand still passes.

func TestAnEventOnlyManualOnlyRulesAllowIsManualOnly(t *testing.T) {
	manual := Rule{Provider: "github", Owner: "acme", Repositories: []string{"shop"}, Branches: []string{"master"}, ManualOnly: true}
	open := Rule{Provider: "github", Owner: "acme", Repositories: []string{"*"}, Branches: []string{"develop"}}
	pol := Policy{Rules: []Rule{manual, open}}

	if ok, _ := pol.Allow(ev("acme", "shop", "master", "", 0)); !ok {
		t.Fatal("a person starting it by hand must still pass the policy")
	}
	if !pol.ManualOnly(ev("acme", "shop", "master", "", 0)) {
		t.Fatal("only a manual-only rule allows it: a webhook must ignore it")
	}
	if pol.ManualOnly(ev("acme", "shop", "develop", "", 0)) {
		t.Fatal("an ordinary rule allows it")
	}
	if pol.ManualOnly(ev("acme", "shop", "feature/x", "", 0)) {
		t.Fatal("nothing allows it: it is refused, not ignored as manual-only")
	}

	both := Policy{Rules: []Rule{manual, {Provider: "github", Owner: "acme", Repositories: []string{"*"}, Branches: []string{"*"}}}}
	if both.ManualOnly(ev("acme", "shop", "master", "", 0)) {
		t.Fatal("another rule allows webhooks for it, so the manual-only one does not hold it back")
	}
	if (Policy{}).ManualOnly(ev("acme", "shop", "master", "", 0)) {
		t.Fatal("an empty policy refuses, it does not ignore")
	}
}
