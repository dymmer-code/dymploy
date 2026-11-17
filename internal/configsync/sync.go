package configsync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dymmer-code/dymploy/internal/config"
)

// Syncer brings one source up to date.
type Syncer struct {
	ConfigPath string // the main configuration file; the drop-in goes in config.d next to it
	Name       string
	Source     config.SourceConfig
	Catalog    config.CatalogConfig
	StateDir   string
	// Client asks a source with a url; nil uses the default one (see Fetch).
	Client *http.Client
	// Reload makes the running daemon load the configuration (the reload of the daemon itself, or a request to it). Nil
	// when there is no daemon to tell: the file is then only put in place.
	Reload func() (string, error)
	Log    *slog.Logger
	Now    func() time.Time
}

// Result is what a run did, or with DryRun what it would do.
type Result struct {
	Revision string
	Changed  bool
	Added    []string // targets
	Removed  []string
	Updated  []string
	Rules    int
}

// State is what is remembered of a source between runs, for `dymploy sync --status`.
type State struct {
	Revision    string    `json:"revision,omitempty"`
	CheckedAt   time.Time `json:"checked_at,omitempty"`
	AppliedAt   time.Time `json:"applied_at,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	LastErrorAt time.Time `json:"last_error_at,omitempty"`
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Syncer) logger() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.New(slog.DiscardHandler)
}

// DropInPath is the file this source writes.
func (s *Syncer) DropInPath() string {
	return filepath.Join(filepath.Dir(s.ConfigPath), config.DropInDir, config.SourceDropIn(s.Name))
}

func (s *Syncer) statePath() string { return filepath.Join(s.StateDir, s.Name+".json") }

// ReadState is the remembered state of the source; a zero State when it has never run.
func (s *Syncer) ReadState() (State, error) {
	var st State
	raw, err := os.ReadFile(s.statePath())
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}

// Run asks the source once. On any failure the file in place (the last good one) is left as it was, the failure is
// remembered and logged, and the error is returned. With dryRun nothing is written or remembered.
func (s *Syncer) Run(ctx context.Context, dryRun bool) (Result, error) {
	unlock, err := s.lock()
	if err != nil {
		return Result{}, err
	}
	defer unlock()
	res, err := s.run(ctx, dryRun)
	if err != nil {
		if !dryRun {
			s.remember(func(st *State) { st.LastError, st.LastErrorAt = err.Error(), s.now() })
		}
		s.logger().Error("configuration source not applied: the last good configuration stays in force", "source", s.Name, "error", err)
		return res, err
	}
	if !dryRun {
		s.remember(func(st *State) {
			st.Revision, st.CheckedAt, st.LastError, st.LastErrorAt = res.Revision, s.now(), "", time.Time{}
			if res.Changed {
				st.AppliedAt = s.now()
			}
		})
	}
	return res, nil
}

func (s *Syncer) run(ctx context.Context, dryRun bool) (Result, error) {
	raw, err := Fetch(ctx, s.Source, s.Client)
	if err != nil {
		return Result{}, err
	}
	answer, err := Parse(raw, s.Source)
	if err != nil {
		return Result{}, err
	}
	gen, err := Render(answer, s.Name, s.Catalog)
	if err != nil {
		return Result{}, fmt.Errorf("the answer is not allowed by the catalogue: %w", err)
	}
	path := s.DropInPath()
	prev, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return Result{}, err
	}
	res := diff(prev, gen)
	if string(prev) == string(gen.YAML) {
		return res, nil
	}
	// The whole configuration, with this file in place of the one there is, must load: collisions with local targets, the
	// files the references point to and every other rule are those of the daemon.
	if _, err := config.LoadWith(s.ConfigPath, map[string][]byte{path: gen.YAML}); err != nil {
		return res, fmt.Errorf("the answer does not load with the rest of the configuration: %w", err)
	}
	res.Changed = true
	if dryRun {
		return res, nil
	}
	if err := s.install(path, prev, gen.YAML); err != nil {
		return res, err
	}
	if s.Reload != nil {
		if _, err := s.Reload(); err != nil {
			s.restore(path, prev)
			return res, fmt.Errorf("the daemon did not accept it, the previous configuration stays: %w", err)
		}
	}
	s.logger().Info("configuration source applied", "source", s.Name, "revision", gen.Revision,
		"targets_added", len(res.Added), "targets_removed", len(res.Removed), "targets_updated", len(res.Updated))
	return res, nil
}

// install puts the new file in place, atomically: the daemon, or a reload from elsewhere, sees the old one or the new one.
func (s *Syncer) install(path string, prev, next []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp") // a leading dot: never read as configuration
	if err := writeSynced(tmp, next); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// restore puts back what was there before (or nothing), and tells the daemon, if there is one.
func (s *Syncer) restore(path string, prev []byte) {
	if prev == nil {
		_ = os.Remove(path)
	} else if err := s.install(path, nil, prev); err != nil {
		s.logger().Error("could not put back the previous configuration of the source", "source", s.Name, "error", err)
		return
	}
	if s.Reload != nil {
		if _, err := s.Reload(); err != nil {
			s.logger().Error("the daemon did not take back the previous configuration of the source", "source", s.Name, "error", err)
		}
	}
}

func writeSynced(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// remember updates the state file; a failure to write it only costs the status, never the synchronisation.
func (s *Syncer) remember(update func(*State)) {
	st, _ := s.ReadState()
	update(&st)
	raw, err := json.MarshalIndent(st, "", "  ")
	if err == nil {
		if err = os.MkdirAll(s.StateDir, 0o700); err == nil {
			tmp := s.statePath() + ".tmp"
			if err = os.WriteFile(tmp, raw, 0o600); err == nil {
				err = os.Rename(tmp, s.statePath())
			}
		}
	}
	if err != nil {
		s.logger().Warn("could not save the state of the source", "source", s.Name, "error", err)
	}
}

// lock stops two runs of the same source at once, from this process or from the command line.
func (s *Syncer) lock() (func(), error) {
	if err := os.MkdirAll(s.StateDir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.StateDir, s.Name+".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another synchronisation of %s is running", s.Name)
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// diff compares the targets of the file in place with the new ones.
func diff(prev []byte, gen Generated) Result {
	res := Result{Revision: gen.Revision, Rules: gen.Rules}
	var old genFile
	_ = yaml.Unmarshal(prev, &old)
	var next genFile
	_ = yaml.Unmarshal(gen.YAML, &next)
	for name, t := range next.Targets {
		switch o, ok := old.Targets[name]; {
		case !ok:
			res.Added = append(res.Added, name)
		case !reflect.DeepEqual(o, t):
			res.Updated = append(res.Updated, name)
		}
	}
	for name := range old.Targets {
		if _, ok := next.Targets[name]; !ok {
			res.Removed = append(res.Removed, name)
		}
	}
	sort.Strings(res.Added)
	sort.Strings(res.Removed)
	sort.Strings(res.Updated)
	return res
}
