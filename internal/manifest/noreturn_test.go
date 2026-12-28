package manifest

import (
	"strings"
	"testing"
)

func TestNoReturnMarksOneStepOfDeploySteps(t *testing.T) {
	base := "version: 1\nbuild:\n  image: {from: \"alpine:3\"}\n  steps: [{run: \"true\"}]\nartifact: {paths: [a]}\ndeploy:\n  target: production\n"
	for yaml, want := range map[string]string{
		"  steps: [{run: a, no_return: true}]\n":                               "",
		"  steps: [{run: a, no_return: true}, {run: b, no_return: true}]\n":    "deploy.steps[1].no_return",
		"  steps: [{run: a}]\n  after: {steps: [{run: b, no_return: true}]}\n": "deploy.after.steps[0].no_return",
	} {
		_, err := Parse([]byte(base + yaml))
		if (want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v, wanted %q", yaml, err, want)
		}
	}
}
