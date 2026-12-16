package cmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/dymmer-code/dymploy/internal/manifest"
)

func newValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate [file-or-directory]",
		Short: "Check a dymploy.yaml before pushing it",
		Long: `Reads dymploy.yaml (the file you give, or the one in the directory you give, or in the
current directory) and reports every problem it finds, with the place of each. It also checks that the
files it refers to exist. It does not contact any server.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			target := "."
			if len(args) == 1 {
				target = args[0]
			}
			dir, names, err := locateAll(target)
			if err != nil {
				return err
			}
			for _, name := range names {
				data, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					return err
				}
				m, err := manifest.Parse(data)
				if err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				if err := m.CheckFiles(os.DirFS(dir)); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				fmt.Fprintf(c.OutOrStdout(), "%s: OK (%s)\n", name, m.Summary())
			}
			return nil
		},
	}
}

// locateAll turns what the user typed into a directory and the manifest names inside it.
func locateAll(target string) (dir string, names []string, err error) {
	fi, err := os.Stat(target)
	if err != nil {
		return "", nil, err
	}
	if !fi.IsDir() {
		return filepath.Dir(target), []string{filepath.Base(target)}, nil
	}
	names, err = manifest.FindAll(os.DirFS(target))
	if errors.Is(err, manifest.ErrNotFound) {
		return "", nil, fmt.Errorf("%s has no dymploy.yaml (or dymploy.yml or dymploy.d/*.yaml)", target)
	}
	if err != nil {
		return "", nil, err
	}
	return target, names, nil
}

func newSchemaCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of dymploy.yaml",
		Long:  "Prints the JSON Schema of dymploy.yaml, for editors: dymploy schema > dymploy.schema.json",
		Args:  cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			_, err := c.OutOrStdout().Write(manifest.Schema())
			return err
		},
	}
}
