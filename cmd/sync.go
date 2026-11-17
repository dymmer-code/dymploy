package cmd

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/spf13/cobra"

	"github.com/dymmer-code/dymploy/internal/config"
	"github.com/dymmer-code/dymploy/internal/configsync"
	"github.com/dymmer-code/dymploy/internal/control"
)

// newSyncers is one Syncer per configured source, in alphabetical order.
func newSyncers(cfg *config.Config, configPath string, log *slog.Logger, reload func() (string, error)) []*configsync.Syncer {
	names := make([]string, 0, len(cfg.ConfigSources))
	for name := range cfg.ConfigSources {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]*configsync.Syncer, 0, len(names))
	for _, name := range names {
		out = append(out, &configsync.Syncer{ConfigPath: configPath, Name: name, Source: cfg.ConfigSources[name], Catalog: cfg.Catalog,
			StateDir: filepath.Join(cfg.DataDir, "state", "sync"), Reload: reload, Log: log})
	}
	return out
}

// syncFirstWait is how long after the start the daemon first asks its sources (a variable for the tests).
var syncFirstWait atomic.Int64

func init() { syncFirstWait.Store(int64(5 * time.Second)) }

// syncLoop asks each source from time to time, until ctx ends: soon after the start, then every interval of the source with
// a little jitter so that servers that share a source do not ask all at once. A failure is logged and remembered by the
// Syncer and never stops the loop or the daemon.
func syncLoop(ctx context.Context, syncers []*configsync.Syncer) {
	for _, s := range syncers {
		go func() {
			first := syncFirstWait.Load()
			wait := time.Duration(first + rand.Int64N(first+1))
			for {
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
				_, _ = s.Run(ctx, false) // the outcome is logged and remembered
				every := s.Source.IntervalOrDefault()
				wait = every - every/10 + time.Duration(rand.Int64N(int64(every/5)+1))
			}
		}()
	}
}

func newSyncCmd() *cobra.Command {
	var configPath, socket string
	var dryRun, status bool
	c := &cobra.Command{
		Use:   "sync [SOURCE...]",
		Short: "Ask the configuration sources now (config_sources) and apply what they say",
		Long: `Asks each source (all of them, or the ones named) for the targets and the policy of its applications, checks the
whole answer against the catalog of the configuration, writes it as config.d/50-source-NAME.yaml and has the running
daemon load it. Anything that is not allowed, or that the daemon refuses, changes nothing: the last good file stays.

--dry-run shows what would change and writes nothing. --status shows when each source was last asked and what it last
said, and fails if any of them is failing.`,
		RunE: func(c *cobra.Command, names []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			syncers := pick(newSyncers(cfg, configPath, slog.New(slog.NewTextHandler(io.Discard, nil)), nil), names)
			if len(syncers) == 0 {
				return fmt.Errorf("no configuration source matches (config_sources has: %s)", strings.Join(sourceNames(cfg), ", "))
			}
			out := c.OutOrStdout()
			if status {
				return showStatus(out, syncers)
			}
			sock, err := socketPath(socket, configPath)
			if err != nil {
				return err
			}
			reload, note := daemonReload(c.Context(), sock)
			var failed []string
			for _, s := range syncers {
				if !dryRun {
					s.Reload = reload
				}
				res, err := s.Run(c.Context(), dryRun)
				if err != nil {
					fmt.Fprintf(out, "%s: %v\n", s.Name, err)
					failed = append(failed, s.Name)
					continue
				}
				fmt.Fprintln(out, describeSync(s.Name, res, dryRun, note))
			}
			if len(failed) > 0 {
				return fmt.Errorf("not applied: %s (the last good configuration stays in force)", strings.Join(failed, ", "))
			}
			return nil
		},
	}
	configFlag(c, &configPath)
	c.Flags().StringVar(&socket, "socket", "", "control socket path (overrides the configuration)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "show what would change, and change nothing")
	c.Flags().BoolVar(&status, "status", false, "show the state of each source instead of asking it")
	return c
}

func sourceNames(cfg *config.Config) []string {
	names := make([]string, 0, len(cfg.ConfigSources))
	for n := range cfg.ConfigSources {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

func pick(all []*configsync.Syncer, names []string) []*configsync.Syncer {
	if len(names) == 0 {
		return all
	}
	var out []*configsync.Syncer
	for _, s := range all {
		for _, n := range names {
			if s.Name == n {
				out = append(out, s)
			}
		}
	}
	return out
}

// daemonReload makes the running daemon reload when there is one; with none, the file is only written and the daemon
// reads it when it starts.
func daemonReload(ctx context.Context, socket string) (func() (string, error), string) {
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return nil, " (the daemon is not running: written, it is read when it starts)"
	}
	_ = conn.Close()
	return func() (string, error) { return (&control.Client{Socket: socket}).Reload(ctx) }, ""
}

func describeSync(name string, res configsync.Result, dryRun bool, note string) string {
	if !res.Changed {
		return fmt.Sprintf("%s: up to date (revision %s)", name, short(res.Revision))
	}
	verb := "applied"
	if dryRun {
		verb = "would apply"
	}
	var parts []string
	for _, p := range []struct {
		sign  string
		names []string
	}{{"+", res.Added}, {"-", res.Removed}, {"~", res.Updated}} {
		for _, n := range p.names {
			parts = append(parts, p.sign+n)
		}
	}
	list := "no target changes"
	if len(parts) > 0 {
		list = strings.Join(parts, " ")
	}
	return fmt.Sprintf("%s: %s revision %s: %s, %d policy rules%s", name, verb, short(res.Revision), list, res.Rules, note)
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

func showStatus(out io.Writer, syncers []*configsync.Syncer) error {
	failing := 0
	for _, s := range syncers {
		st, err := s.ReadState()
		if err != nil {
			return err
		}
		switch {
		case st.CheckedAt.IsZero() && st.LastErrorAt.IsZero():
			fmt.Fprintf(out, "%s: never asked\n", s.Name)
		default:
			fmt.Fprintf(out, "%s: revision %s, last asked %s, last changed %s\n", s.Name, short(st.Revision), stamp(st.CheckedAt), stamp(st.AppliedAt))
		}
		if st.LastError != "" {
			failing++
			fmt.Fprintf(out, "  failing since %s: %s\n", stamp(st.LastErrorAt), st.LastError)
		}
	}
	if failing > 0 {
		return fmt.Errorf("%d source(s) failing", failing)
	}
	return nil
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.Format(time.RFC3339)
}
