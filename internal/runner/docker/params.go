package docker

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/dymmer-code/dymploy/internal/buildparam"
	"github.com/dymmer-code/dymploy/internal/deploy"
	"github.com/dymmer-code/dymploy/internal/job"
	"github.com/dymmer-code/dymploy/internal/manifest"
)

// Params is the runner's configuration (runner.params in the daemon's configuration).
type Params struct {
	// AllowedTargets narrows an app job to locally accepted targets; nil leaves ordinary jobs unchanged.
	AllowedTargets []string `json:"allowed_targets"`
	// BuildParams are the variables of environment the application gives to this run (backlog dymploy #42): the build and the
	// deployment get them below the env of each step and below dymploy's own variables.
	BuildParams map[string]string `json:"build_params"`
	// SecretsSources says, by target, whose secrets the application's destinations are given; they take the place of the
	// source the target has in the configuration.
	SecretsSources map[string]job.SecretsSource `json:"secrets_sources"`
	// Depth and Submodules are for the clone that precedes the build. Submodules are refused: a build
	// could alter the git directories of its submodules and have the daemon run what it planted.
	Depth      int  `json:"depth"`
	Submodules bool `json:"submodules"`
	// CacheScope says who shares a build cache: "repository" (the default) or "branch". With "branch" a
	// build only reuses what builds of its own branch left, so a branch the policy trusts less cannot plant
	// something in the cache that a more trusted one builds from.
	CacheScope string `json:"cache_scope"`
	// Limits are the most a build may use and what it gets when its definition says nothing. A
	// definition that asks for more is refused. Unset values are 4g, 2 cpus and 1h. NoFile (open files of
	// the containers) is the exception: unset, the containers keep the container engine's own limit and a
	// definition may ask for any value up to manifest.MaxNoFile.
	Limits struct {
		Memory  string  `json:"memory"`
		CPUs    float64 `json:"cpus"`
		Timeout string  `json:"timeout"`
		NoFile  int     `json:"nofile"`
	} `json:"limits"`
}

// Defaults of the limits.
const (
	DefaultMemory  = "4g"
	DefaultCPUs    = 2.0
	DefaultTimeout = time.Hour
)

// ParseParams reads and checks the runner's parameters; nil or empty means all defaults. Unknown keys
// are an error. Call it at start-up so that a typo is found then, not at the first job.
func ParseParams(raw json.RawMessage) (Params, error) {
	var p Params
	if len(bytes.TrimSpace(raw)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return Params{}, fmt.Errorf("the docker runner's params are invalid: %w", err)
		}
	}
	if p.Submodules {
		return Params{}, fmt.Errorf("the docker runner's params are invalid: submodules are not supported (a build could alter the git directories of its submodules)")
	}
	if err := buildparam.ValidValues(p.BuildParams); err != nil {
		return Params{}, fmt.Errorf("the docker runner's params are invalid: build_params: %w", err)
	}
	switch p.CacheScope {
	case "":
		p.CacheScope = ScopeRepository
	case ScopeRepository, ScopeBranch:
	default:
		return Params{}, fmt.Errorf("the docker runner's params are invalid: cache_scope %q must be %q or %q", p.CacheScope, ScopeRepository, ScopeBranch)
	}
	if p.Limits.Memory == "" {
		p.Limits.Memory = DefaultMemory
	}
	if _, err := memoryBytes(p.Limits.Memory); err != nil {
		return Params{}, fmt.Errorf("the docker runner's params are invalid: limits.memory: %w", err)
	}
	switch {
	case p.Limits.CPUs == 0:
		p.Limits.CPUs = DefaultCPUs
	case p.Limits.CPUs < 0 || p.Limits.CPUs > 64:
		return Params{}, fmt.Errorf("the docker runner's params are invalid: limits.cpus must be greater than 0 and at most 64")
	}
	if p.Limits.NoFile < 0 || p.Limits.NoFile > manifest.MaxNoFile {
		return Params{}, fmt.Errorf("the docker runner's params are invalid: limits.nofile must be between 1 and %d (or unset)", manifest.MaxNoFile)
	}
	if p.Limits.Timeout == "" {
		p.Limits.Timeout = DefaultTimeout.String()
	}
	if d, err := time.ParseDuration(p.Limits.Timeout); err != nil || d < time.Second {
		return Params{}, fmt.Errorf("the docker runner's params are invalid: limits.timeout %q is not a duration of at least 1s", p.Limits.Timeout)
	}
	return p, nil
}

// cloneParams are the parameters the clone step understands.
func (p Params) cloneParams() json.RawMessage {
	raw, _ := json.Marshal(struct {
		Depth int `json:"depth"`
	}{p.Depth})
	return raw
}

// memoryBytes converts a size written like the manifest does (512m, 2g, 64k).
func memoryBytes(s string) (int64, error) {
	if len(s) < 2 {
		return 0, fmt.Errorf("%q is not a size (use a number and k, m or g)", s)
	}
	n, err := strconv.ParseInt(s[:len(s)-1], 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%q is not a size (use a number and k, m or g)", s)
	}
	switch s[len(s)-1] {
	case 'k':
		return n << 10, nil
	case 'm':
		return n << 20, nil
	case 'g':
		return n << 30, nil
	}
	return 0, fmt.Errorf("%q is not a size (use a number and k, m or g)", s)
}

// effective is what one build is allowed to use.
type effective struct {
	memory  string
	cpus    float64
	timeout time.Duration
	nofile  int // 0: the engine's own limit
}

// resolve applies the server's limits to a definition: what it does not ask for is the server's
// default, and what it asks for beyond the server's maximum is an error that names both.
func (p Params) resolve(l manifest.Limits) (effective, error) {
	e := effective{memory: p.Limits.Memory, cpus: p.Limits.CPUs, nofile: p.Limits.NoFile}
	e.timeout, _ = time.ParseDuration(p.Limits.Timeout)
	max, _ := memoryBytes(p.Limits.Memory)
	if l.Memory != "" {
		want, _ := memoryBytes(l.Memory) // already validated by the manifest
		if want > max {
			return effective{}, fmt.Errorf("build.limits.memory %s is more than this server allows (%s)", l.Memory, p.Limits.Memory)
		}
		e.memory = l.Memory
	}
	if l.CPUs != nil {
		if *l.CPUs > p.Limits.CPUs {
			return effective{}, fmt.Errorf("build.limits.cpus %g is more than this server allows (%g)", *l.CPUs, p.Limits.CPUs)
		}
		e.cpus = *l.CPUs
	}
	if l.NoFile != nil {
		if p.Limits.NoFile > 0 && *l.NoFile > p.Limits.NoFile {
			return effective{}, fmt.Errorf("build.limits.nofile %d is more than this server allows (%d)", *l.NoFile, p.Limits.NoFile)
		}
		e.nofile = *l.NoFile
	}
	if t := l.Timeout.D(); t > e.timeout {
		return effective{}, fmt.Errorf("build.limits.timeout %s is more than this server allows (%s)", t, e.timeout)
	} else {
		e.timeout = t
	}
	return e, nil
}

// errNoDestination is what a definition that names no target gets when the run is not for an application with destinations.
var errNoDestination = errors.New("this definition does not say where to deploy (it names no target) and this run is not for an application " +
	"that does: name a target in deploy, or start it from an application")

// fillTargets lets an application say where its definition deploys (backlog dymploy #46): a definition that names no target
// goes to the destinations the person accepted for the application, one at a time in the order of the application. A
// definition that names one keeps it (and authorizeTargets checks that the application accepted it).
func (p Params) fillTargets(d *manifest.Deploy) error {
	if len(d.TargetNames()) > 0 {
		return nil
	}
	if len(p.AllowedTargets) == 0 {
		return errNoDestination
	}
	d.Target, d.Targets = "", slices.Clone(p.AllowedTargets)
	return nil
}

// applySecretsSources makes the targets of this run ask for the secrets the application says. The specification is
// copied: the configured target is shared with other runs.
func (p Params) applySecretsSources(targets []deploy.Target) {
	for i := range targets {
		source, ok := p.SecretsSources[targets[i].Name]
		if !ok || targets[i].Secrets == nil {
			continue
		}
		spec := *targets[i].Secrets
		spec.Project, spec.Environment, spec.Deployment = source.Project, source.Environment, source.Deployment
		spec.FromApplication = true
		targets[i].Secrets = &spec
	}
}

func (p Params) authorizeTargets(names []string) error {
	if p.AllowedTargets == nil {
		return nil
	}
	for _, name := range names {
		if !slices.Contains(p.AllowedTargets, name) {
			return fmt.Errorf("target %q is not accepted for this application", name)
		}
	}
	return nil
}
