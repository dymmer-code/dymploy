package controlplane

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dymmer-code/dymploy/internal/buildparam"
)

// Limits of the build params of an application (backlog dymploy #42).
const (
	MaxBuildParams     = buildparam.MaxCount
	MaxBuildParamValue = buildparam.MaxValue
)

// ErrInvalidParams is a definition or a request with build params that cannot be used. The caller can tell it from an
// application that is not accepted or a service that is not available.
var ErrInvalidParams = errors.New("invalid build parameters")

// ValidateBuildParams checks the params an application brings: their names (a variable of environment, not one of dymploy's),
// that none is repeated, how many they are and how long a default is.
func (a Application) ValidateBuildParams() error {
	if len(a.BuildParams) > MaxBuildParams {
		return fmt.Errorf("%w: %d params, at most %d", ErrInvalidParams, len(a.BuildParams), MaxBuildParams)
	}
	seen := make(map[string]bool, len(a.BuildParams))
	for _, p := range a.BuildParams {
		if err := buildparam.ValidName(p.Name); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidParams, err)
		}
		switch {
		case seen[p.Name]:
			return fmt.Errorf("%w: %q is repeated", ErrInvalidParams, p.Name)
		case len(p.Default) > MaxBuildParamValue:
			return fmt.Errorf("%w: the default of %q is longer than %d bytes", ErrInvalidParams, p.Name, MaxBuildParamValue)
		}
		seen[p.Name] = true
	}
	return nil
}

// ResolveParams gives the value of every param of the application for one run: the one given, when someone started it by
// hand, or else the default (empty when there is none). It refuses a name the application does not declare and a value that
// is too long: a run never gets a variable the definition did not accept. The names are returned sorted, for the record.
func (a Application) ResolveParams(given map[string]string) (values map[string]string, names []string, err error) {
	if err := a.ValidateBuildParams(); err != nil {
		return nil, nil, err
	}
	declared := make(map[string]string, len(a.BuildParams))
	for _, p := range a.BuildParams {
		declared[p.Name] = p.Default
	}
	for name, v := range given {
		if _, ok := declared[name]; !ok {
			return nil, nil, fmt.Errorf("%w: %q is not a param of this application", ErrInvalidParams, name)
		}
		if len(v) > MaxBuildParamValue {
			return nil, nil, fmt.Errorf("%w: the value of %q is longer than %d bytes", ErrInvalidParams, name, MaxBuildParamValue)
		}
	}
	values = make(map[string]string, len(declared))
	for name, def := range declared {
		if v, ok := given[name]; ok {
			values[name] = v
		} else {
			values[name] = def
		}
		names = append(names, name)
	}
	slices.Sort(names)
	return values, names, nil
}
