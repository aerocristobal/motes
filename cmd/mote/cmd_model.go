// SPDX-License-Identifier: MIT
package main

import (
	"fmt"

	"github.com/spf13/cobra"
	"motes/internal/localmodel"
)

// UI philosophy Rule 5: `model` earns a top-level command because managing
// downloaded weights is not an operation on motes or any existing noun.
var modelCmd = &cobra.Command{
	Use:   "model",
	Short: "Manage local models for the dream cycle",
}

var modelPullCmd = &cobra.Command{
	Use:   "pull [name]",
	Short: "Download a model and the llama.cpp runtime (default " + localmodel.DefaultModel + ")",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := localmodel.DefaultModel
		if len(args) > 0 {
			name = args[0]
		}
		m, ok := localmodel.Lookup(name)
		if !ok {
			return fmt.Errorf("unknown model %q (see `mote model ls`)", name)
		}
		store, err := localmodel.DefaultStore()
		if err != nil {
			return err
		}
		out := cmd.OutOrStdout()
		fmt.Fprintf(out, "%s: %s, license %s (%s)\n", m.Name, modelSize(m), m.License, m.Repo)
		if err := store.Pull(cmd.Context(), name, out); err != nil {
			return err
		}
		fmt.Fprintf(out, "%s is ready\n", name)
		return nil
	},
}

var modelLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List available and downloaded models",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		store, err := localmodel.DefaultStore()
		if err != nil {
			return err
		}
		for _, m := range localmodel.Catalog() {
			state := "-"
			if store.Installed(m.Name) {
				state = "installed"
			} else if store.ModelPresent(m.Name) {
				state = "no-runtime"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%-16s %-10s %8s  %s\n", m.Name, state, modelSize(m), m.License)
		}
		return nil
	},
}

var modelRmCmd = &cobra.Command{
	Use:   "rm <name>",
	Short: "Delete a downloaded model",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		store, err := localmodel.DefaultStore()
		if err != nil {
			return err
		}
		if err := store.Remove(args[0]); err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "removed %s\n", args[0])
		return nil
	},
}

func modelSize(m localmodel.Model) string {
	return fmt.Sprintf("%.1f GB", float64(m.SizeBytes)/1e9)
}

func init() {
	modelCmd.AddCommand(modelPullCmd, modelLsCmd, modelRmCmd)
	rootCmd.AddCommand(modelCmd)
}
