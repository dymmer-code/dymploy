// Package buildparam is what the control plane, the runner and the deployment agree on about the build params of an
// application (backlog dymploy #42): variables of environment, with a name that is not one of dymploy's, a few of them and
// short values.
package buildparam

import (
	"fmt"
	"regexp"
	"strings"
)

// Limits of the build params.
const (
	MaxCount = 64
	MaxValue = 4096
)

// ReservedPrefix starts the names of the variables dymploy sets itself. A param never takes one of them, so what a run says
// about itself (the commit, the artifact, the secrets file) cannot be changed from the definition of an application.
const ReservedPrefix = "DYMPLOY_"

var name = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidName says whether name can be the name of a build param.
func ValidName(n string) error {
	switch {
	case !name.MatchString(n):
		return fmt.Errorf("%q is not a name of a variable of environment", n)
	case strings.HasPrefix(strings.ToUpper(n), ReservedPrefix):
		return fmt.Errorf("%q: the names that start with %s are dymploy's", n, ReservedPrefix)
	}
	return nil
}

// ValidValues checks the values of a run: how many, their names and how long they are.
func ValidValues(m map[string]string) error {
	if len(m) > MaxCount {
		return fmt.Errorf("%d build params, at most %d", len(m), MaxCount)
	}
	for n, v := range m {
		if err := ValidName(n); err != nil {
			return err
		}
		if len(v) > MaxValue {
			return fmt.Errorf("the value of %q is longer than %d bytes", n, MaxValue)
		}
	}
	return nil
}
