package main

import (
	"context"
	"fmt"

	"github.com/artifact-studio/studio/internal/client"
	"github.com/spf13/cobra"
)

func newDSCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "ds", Short: "Manage design systems"}
	command.AddCommand(
		&cobra.Command{
			Use: "generate <ds-id>", Short: "Generate design-system files from tokens", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
					result, err := c.GenerateDesignSystem(ctx, args[0])
					if err != nil {
						return err
					}
					if result == nil {
						result = map[string]any{}
					}
					result["ok"] = true
					if _, hasFiles := result["files"]; !hasFiles {
						result["files"] = []string{"project/tokens.css", "project/DESIGN.md", "project/manifest.json"}
					}
					if options.json {
						return writeCommandJSON(cmd, result)
					}
					files, err := designSystemFilesFromResult(result)
					if err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Generated files for %s:\n", args[0])
					for _, file := range files {
						fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", file)
					}
					return nil
				})
			},
		},
		&cobra.Command{
			Use: "install <ds-id> <target-id>", Short: "Install a design system into an artifact", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
					result, err := c.InstallDesignSystem(ctx, args[0], args[1])
					if err != nil {
						return err
					}
					if result == nil {
						result = map[string]any{}
					}
					result["ok"] = true
					if options.json {
						return writeCommandJSON(cmd, result)
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Installed design system %s into %s\n", args[0], args[1])
					return nil
				})
			},
		},
	)
	return command
}

func designSystemFilesFromResult(value any) ([]string, error) {
	var files []string
	if err := decodeResultField(value, "files", "design-system generate result", &files); err != nil {
		return nil, err
	}
	return files, nil
}
