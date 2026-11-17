package configsync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dymmer-code/dymploy/internal/config"
)

// Answer is what a source says (the contract of the control plane, schema_version 1): the applications of a platform with
// the repositories they build and the targets they deploy to. Only the fields below are read; the rest of what an answer
// may carry is ignored, so a source cannot ask for anything that is not here.
type Answer struct {
	SchemaVersion int    `json:"schema_version"`
	BuilderID     string `json:"builder_id"`
	Namespace     string `json:"namespace"`
	Revision      string `json:"revision"`
	Status        string `json:"status"`
	Applications  []App  `json:"applications"`
}

// App is one application of the answer.
type App struct {
	ID         string `json:"id"`
	OwnerID    string `json:"owner_id"`
	ManualOnly bool   `json:"manual_only"`
	Repository struct {
		Provider        string   `json:"provider"`
		Owner           string   `json:"owner"`
		Name            string   `json:"name"`
		Branches        []string `json:"branches"`
		Tags            []string `json:"tags"`
		InstallationIDs []int64  `json:"installation_ids"`
	} `json:"repository"`
	Targets []AppTarget `json:"targets"`
}

// AppTarget is a target of an application, as a source writes it: the names of the key, the known_hosts and the secrets,
// never their paths or commands.
type AppTarget struct {
	Name          string `json:"name"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	UploadDir     string `json:"upload_dir"`
	SSHKeyRef     string `json:"ssh_key_ref"`
	KnownHostsRef string `json:"known_hosts_ref"`
	SecretsRef    string `json:"secrets_ref"`
	// SecretsSource says whose secrets the command of secrets_ref is asked for (backlog dymploy #456): names the platform
	// knows, handed to that command as variables of environment. It selects; it never names a program or a path.
	SecretsSource *SecretsSource `json:"secrets_source"`
}

// SecretsSource is the project, environment and deployment of the secrets of a target.
type SecretsSource struct {
	Project     string `json:"project"`
	Environment string `json:"environment"`
	Deployment  string `json:"deployment"`
}

// Parse reads an answer, checking its shape and that it is meant for this source.
func Parse(raw []byte, src config.SourceConfig) (Answer, error) {
	var a Answer
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&a); err != nil {
		return a, fmt.Errorf("the answer is not valid JSON: %w", err)
	}
	if dec.More() {
		return a, errors.New("the answer has more than one JSON document")
	}
	switch {
	case a.SchemaVersion != 1:
		return a, fmt.Errorf("schema_version %d is not supported (1 is)", a.SchemaVersion)
	case a.Status != "" && a.Status != "ok":
		return a, fmt.Errorf("the source says its state is %q", a.Status)
	case !revisionRE.MatchString(a.Revision):
		return a, errors.New("the answer has no valid revision")
	case a.Applications == nil || len(a.Applications) > 1000:
		return a, errors.New("applications must be a list of at most 1000")
	case src.BuilderID != "" && a.BuilderID != src.BuilderID:
		return a, errors.New("the answer is for another builder")
	case src.Namespace != "" && a.Namespace != src.Namespace:
		return a, errors.New("the answer is for another namespace")
	}
	return a, nil
}

var (
	revisionRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	nameRE     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// Generated is what an answer becomes: the YAML of the drop-in file and what is in it, for showing.
type Generated struct {
	Revision string
	YAML     []byte
	Targets  []string // sorted names
	Rules    int
}

type genRule struct {
	Provider      string   `yaml:"provider"`
	Owner         string   `yaml:"owner"`
	Repositories  []string `yaml:"repositories"`
	Branches      []string `yaml:"branches,omitempty"`
	Tags          []string `yaml:"tags,omitempty"`
	Installations []int64  `yaml:"installations,omitempty"`
	Webhook       *bool    `yaml:"webhook,omitempty"`
}

type genTarget struct {
	Host       string                `yaml:"host"`
	Port       int                   `yaml:"port,omitempty"`
	User       string                `yaml:"user"`
	KeyFile    string                `yaml:"key_file"`
	KnownHosts string                `yaml:"known_hosts"`
	UploadDir  string                `yaml:"upload_dir,omitempty"`
	Allow      []genRule             `yaml:"allow"`
	Secrets    *config.SecretsConfig `yaml:"secrets,omitempty"`
}

type genFile struct {
	Targets map[string]*genTarget `yaml:"targets,omitempty"`
	Policy  []genRule             `yaml:"policy,omitempty"`
}

// Render checks the whole answer against the catalogue and writes the drop-in. The first thing that is not allowed
// refuses all of it: half of an answer is not applied. The rest of the checks (names, hosts, users, the files that the
// references point to) are those of loading the configuration, which the caller makes with the result before it is put in place.
func Render(a Answer, name string, cat config.CatalogConfig) (Generated, error) {
	owners := map[string]bool{}
	for _, o := range cat.Owners {
		owners[o] = true
	}
	file := genFile{Targets: map[string]*genTarget{}}
	seenApps := map[string]bool{}
	for _, app := range a.Applications {
		if app.ID == "" || seenApps[app.ID] {
			return Generated{}, errors.New("an application has no id, or its id is repeated")
		}
		seenApps[app.ID] = true
		rule, err := ruleOf(app, cat, owners)
		if err != nil {
			return Generated{}, fmt.Errorf("application %s: %w", app.ID, err)
		}
		file.Policy = addRule(file.Policy, rule)
		if len(app.Targets) == 0 {
			return Generated{}, fmt.Errorf("application %s: it has no targets", app.ID)
		}
		for _, t := range app.Targets {
			if err := addTarget(file.Targets, t, rule, cat); err != nil {
				return Generated{}, fmt.Errorf("application %s, target %q: %w", app.ID, t.Name, err)
			}
		}
	}
	if len(file.Targets) > cat.MaxTargetsOrDefault() {
		return Generated{}, fmt.Errorf("the answer defines %d targets and the catalogue allows %d", len(file.Targets), cat.MaxTargetsOrDefault())
	}
	body, err := yaml.Marshal(file)
	if err != nil {
		return Generated{}, err
	}
	names := make([]string, 0, len(file.Targets))
	for n := range file.Targets {
		names = append(names, n)
	}
	sort.Strings(names)
	head := fmt.Sprintf("# Generated by `dymploy sync` from the source %q, revision %s.\n# Do not edit it: the next synchronisation replaces it.\n", name, a.Revision)
	return Generated{Revision: a.Revision, YAML: append([]byte(head), body...), Targets: names, Rules: len(file.Policy)}, nil
}

func ruleOf(app App, cat config.CatalogConfig, owners map[string]bool) (genRule, error) {
	r := app.Repository
	switch {
	case !owners[app.OwnerID]:
		return genRule{}, errors.New("its owner is not in catalog.owners")
	case !nameRE.MatchString(r.Provider) || !nameRE.MatchString(r.Owner) || !nameRE.MatchString(r.Name):
		return genRule{}, errors.New("its repository is not valid")
	case len(r.Branches)+len(r.Tags) == 0:
		return genRule{}, errors.New("it names no branch and no tag: nothing could be built")
	case len(r.Branches) > 50 || len(r.Tags) > 50 || len(r.InstallationIDs) > 100:
		return genRule{}, errors.New("too many branches, tags or installations")
	}
	for _, ref := range append(append([]string{}, r.Branches...), r.Tags...) {
		if ref == "" || len(ref) > 200 || strings.ContainsAny(ref, "*?[]") {
			return genRule{}, fmt.Errorf("the reference %q is not a single name: patterns are not accepted from a source", ref)
		}
	}
	rule := genRule{Provider: r.Provider, Owner: r.Owner, Repositories: []string{r.Name},
		Branches: sortedCopy(r.Branches), Tags: sortedCopy(r.Tags)}
	if len(r.InstallationIDs) > 0 {
		rule.Installations = append([]int64(nil), r.InstallationIDs...)
		sort.Slice(rule.Installations, func(i, j int) bool { return rule.Installations[i] < rule.Installations[j] })
	}
	if app.ManualOnly {
		no := false
		rule.Webhook = &no
	}
	return rule, nil
}

func addTarget(targets map[string]*genTarget, t AppTarget, rule genRule, cat config.CatalogConfig) error {
	if !nameRE.MatchString(t.Name) {
		return errors.New("the name is not valid")
	}
	if !cat.HostAllowed(t.Host) {
		return fmt.Errorf("the host %q is not in catalog.allowed_hosts", t.Host)
	}
	key, ok := cat.SSHKeys[t.SSHKeyRef]
	if !ok {
		return fmt.Errorf("ssh_key_ref %q is not in the catalogue", t.SSHKeyRef)
	}
	known, ok := cat.KnownHosts[t.KnownHostsRef]
	if !ok {
		return fmt.Errorf("known_hosts_ref %q is not in the catalogue", t.KnownHostsRef)
	}
	next := &genTarget{Host: t.Host, Port: t.Port, User: t.User, KeyFile: key, KnownHosts: known, UploadDir: t.UploadDir}
	if t.SecretsRef != "" {
		s, ok := cat.Secrets[t.SecretsRef]
		if !ok {
			return fmt.Errorf("secrets_ref %q is not in the catalogue", t.SecretsRef)
		}
		if src := t.SecretsSource; src != nil {
			s.Source = &config.SecretsSource{Project: src.Project, Environment: src.Environment, Deployment: src.Deployment}
		}
		next.Secrets = &s
	}
	if prev, dup := targets[t.Name]; dup {
		// The same name from two applications must be the same machine, user and credentials: what differs is who may use it.
		keep := prev.Allow
		prev.Allow = nil
		same := reflect.DeepEqual(prev, next)
		prev.Allow = keep
		if !same {
			return errors.New("another application defines a target with this name differently")
		}
		next = prev
	}
	targets[t.Name] = next
	// Whether a webhook may start the run is a matter of the policy; a target only says which repositories may use it.
	allow := rule
	allow.Webhook = nil
	next.Allow = addRule(next.Allow, allow)
	return nil
}

func addRule(rules []genRule, r genRule) []genRule {
	for _, have := range rules {
		if reflect.DeepEqual(have, r) {
			return rules
		}
	}
	return append(rules, r)
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}
