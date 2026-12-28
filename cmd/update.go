package cmd

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dymmer-code/dymploy/internal/update"
)

func newUpdateCmd(version string) *cobra.Command {
	var check bool
	var wanted, url string
	c := &cobra.Command{
		Use:   "update",
		Short: "Update this dymploy binary from its releases",
		Long: `Downloads a release of dymploy, verifies its SHA-256 against the release's checksums.txt, checks that
the new binary runs and puts it in place of this one, which is kept beside it as <name>.previous.

It needs permission to write where the binary is (usually: run it with sudo). A dymploy that is already
serving goes on with the old version until you restart its service.`,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			u := update.Updater{URL: url, OS: runtime.GOOS, Arch: runtime.GOARCH, Executable: exe}
			out := c.OutOrStdout()
			target := wanted
			if target == "" {
				if target, err = u.Latest(c.Context()); err != nil {
					return err
				}
			} else if !strings.HasPrefix(target, "v") {
				target = "v" + target
			}
			fmt.Fprintf(out, "installed: %s\n", version)
			if wanted == "" {
				fmt.Fprintf(out, "latest:    %s\n", target)
			}
			if target == version {
				fmt.Fprintln(out, "nothing to do")
				return nil
			}
			if check {
				fmt.Fprintln(out, "run `dymploy update` to install it")
				return nil
			}
			if err := u.Install(c.Context(), target); err != nil {
				return err
			}
			fmt.Fprintf(out, "updated to %s\nrestart the dymploy service to use it (`dymploy stop --graceful` lets its jobs end first)\n", target)
			return nil
		},
	}
	c.Flags().BoolVar(&check, "check", false, "only say which version is installed and which is the latest")
	c.Flags().StringVar(&wanted, "version", "", "install this version instead of the latest (also to go back)")
	c.Flags().StringVar(&url, "releases-url", update.DefaultURL, "where the releases are (a mirror)")
	return c
}
