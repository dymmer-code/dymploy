package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// SourceConfig is a place this server asks for configuration (backlog dymploy #29): an HTTPS address, or a program on this
// machine, that answers with the applications of a platform. Exactly one of the two. What it answers is checked against the
// Catalog and written as a drop-in file; it never changes anything else.
type SourceConfig struct {
	// URL is asked with GET, sending the content of CredentialFile as a bearer token. It must be https.
	URL            string `yaml:"url"`
	CredentialFile string `yaml:"credential_file"`
	// Command is the program (absolute path) and its arguments, run without a shell and with a minimal environment; it
	// prints the answer on its standard output.
	Command []string `yaml:"command"`
	// EnvFile is an optional file of NAME=value lines added to the command's environment (the credential it needs).
	EnvFile string `yaml:"env_file"`
	// Interval is how often the daemon asks; default 5m, at least 1m.
	Interval time.Duration `yaml:"interval"`
	// BuilderID and Namespace, when set, must be what the answer says it is for: an answer meant for another builder is
	// refused instead of applied.
	BuilderID string `yaml:"builder_id"`
	Namespace string `yaml:"namespace"`
}

// CatalogConfig is what the administrator of this server allows a source to ask for. What is not here cannot be asked
// for, and an answer that asks for it is refused as a whole.
type CatalogConfig struct {
	// Owners are the identifiers of the owners (as the source names them) whose applications are accepted.
	Owners []string `yaml:"owners"`
	// AllowedHosts are the machines a target may point to: a host name, a name with a leading "*." for its subdomains,
	// an address or a CIDR range.
	AllowedHosts []string `yaml:"allowed_hosts"`
	// MaxTargets bounds the targets one source may define; default 100.
	MaxTargets int `yaml:"max_targets"`
	// SSHKeys, KnownHosts and Secrets map the names a source uses (ssh_key_ref, known_hosts_ref, secrets_ref) to the
	// local files and commands. A path or a command never comes from a source.
	SSHKeys    map[string]string        `yaml:"ssh_keys"`
	KnownHosts map[string]string        `yaml:"known_hosts"`
	Secrets    map[string]SecretsConfig `yaml:"secrets"`
}

// MaxTargetsOrDefault is MaxTargets, or 100 when it is not set.
func (c CatalogConfig) MaxTargetsOrDefault() int {
	if c.MaxTargets == 0 {
		return 100
	}
	return c.MaxTargets
}

// IntervalOrDefault is Interval, or five minutes when it is not set.
func (s SourceConfig) IntervalOrDefault() time.Duration {
	if s.Interval == 0 {
		return 5 * time.Minute
	}
	return s.Interval
}

var (
	sourceNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)
	refNameRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)
)

// SourceDropIn is the name of the drop-in file a source writes (in config.d).
func SourceDropIn(name string) string { return "50-source-" + name + ".yaml" }

func (c *Config) validateSources() error {
	if err := c.Catalog.validate(); err != nil {
		return err
	}
	names := make([]string, 0, len(c.ConfigSources))
	for name := range c.ConfigSources {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) > 8 {
		return errors.New("config_sources: at most 8 sources")
	}
	for _, name := range names {
		if !sourceNameRE.MatchString(name) {
			return fmt.Errorf("config_sources.%s: the name must be lowercase letters, digits and -", name)
		}
		if err := c.ConfigSources[name].validate(); err != nil {
			return fmt.Errorf("config_sources.%s: %w", name, err)
		}
	}
	if len(names) > 0 && len(c.Catalog.Owners) == 0 {
		return errors.New("config_sources needs catalog.owners: with none, nothing a source says would be accepted")
	}
	return nil
}

func (s SourceConfig) validate() error {
	switch {
	case (s.URL == "") == (len(s.Command) == 0):
		return errors.New("give url or command, one of the two")
	case s.Interval < 0 || (s.Interval != 0 && s.Interval < time.Minute) || s.Interval > 24*time.Hour:
		return errors.New("interval must be between 1m and 24h")
	case len(s.BuilderID) > 100 || len(s.Namespace) > 100:
		return errors.New("builder_id and namespace are at most 100 bytes")
	}
	if s.URL != "" {
		u, err := url.Parse(s.URL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return errors.New("url must be https, without credentials or fragment")
		}
		if !filepath.IsAbs(s.CredentialFile) {
			return errors.New("credential_file must be an absolute path: the answer is asked for with a token")
		}
		if s.EnvFile != "" {
			return errors.New("env_file is for command")
		}
		return nil
	}
	if !filepath.IsAbs(s.Command[0]) {
		return errors.New("command[0] must be an absolute path")
	}
	if s.CredentialFile != "" {
		return errors.New("credential_file is for url: a command gets its credential in env_file")
	}
	if s.EnvFile != "" && !filepath.IsAbs(s.EnvFile) {
		return errors.New("env_file must be an absolute path")
	}
	return nil
}

func (c CatalogConfig) validate() error {
	if c.MaxTargets < 0 || c.MaxTargets > 1000 {
		return errors.New("catalog.max_targets must be between 0 and 1000")
	}
	if len(c.Owners) > 1000 {
		return errors.New("catalog.owners: at most 1000")
	}
	for _, o := range c.Owners {
		if o == "" || len(o) > 100 {
			return errors.New("catalog.owners: each one is a nonempty text of at most 100 bytes")
		}
	}
	for _, h := range c.AllowedHosts {
		if !allowedHostOK(h) {
			return fmt.Errorf("catalog.allowed_hosts: %q is not a host name, a *.name, an address or a CIDR range", h)
		}
	}
	for what, refs := range map[string]map[string]string{"ssh_keys": c.SSHKeys, "known_hosts": c.KnownHosts} {
		for name, p := range refs {
			if !refNameRE.MatchString(name) || !filepath.IsAbs(p) {
				return fmt.Errorf("catalog.%s.%s: the name is letters, digits, . _ - and the path is absolute", what, name)
			}
		}
	}
	for name, s := range c.Secrets {
		if !refNameRE.MatchString(name) || len(s.Command) == 0 || !filepath.IsAbs(s.Command[0]) ||
			(s.EnvFile != "" && !filepath.IsAbs(s.EnvFile)) || s.Timeout < 0 || s.Timeout > 5*time.Minute || s.Source != nil {
			return fmt.Errorf("catalog.secrets.%s: a command with an absolute program (and an absolute env_file, a timeout of at most 5m, no source: that comes from the platform)", name)
		}
	}
	return nil
}

func allowedHostOK(h string) bool {
	if _, err := netip.ParsePrefix(h); err == nil {
		return true
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return true
	}
	h = strings.TrimPrefix(h, "*.")
	return h != "" && len(h) <= 253 && !strings.ContainsAny(h, " /@:*\t\n")
}

// HostAllowed says whether a target may point to the host: it is listed, or it is an address inside a listed range, or a
// name under a listed "*." entry. Names are never resolved here: what is allowed is what is written, not what it resolves to
// at the moment.
func (c CatalogConfig) HostAllowed(host string) bool {
	addr, addrErr := netip.ParseAddr(host)
	for _, h := range c.AllowedHosts {
		switch {
		case h == host:
			return true
		case strings.HasPrefix(h, "*."):
			if addrErr != nil && strings.HasSuffix(host, h[1:]) && len(host) > len(h)-1 {
				return true
			}
		default:
			if p, err := netip.ParsePrefix(h); err == nil && addrErr == nil && p.Contains(addr) {
				return true
			}
		}
	}
	return false
}
