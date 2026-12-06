package main

import (
	"context"
	"encoding/json"
	"fmt"

	mcpservice "github.com/agent-studio/studio/internal/mcp"
	"github.com/spf13/cobra"
)

func newDSCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "ds", Short: "Manage design systems"}
	command.AddCommand(
		&cobra.Command{
			Use: "generate <ds-id>", Short: "Generate design-system files from tokens", Args: cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
					result, err := service.GenerateDesignSystem(ctx, args[0])
					if err != nil {
						return err
					}
					if options.json {
						return writeCommandJSON(cmd, result)
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Generated files for %s:\n", args[0])
					for _, file := range designSystemFilesFromResult(result) {
						fmt.Fprintf(cmd.OutOrStdout(), "  %s\n", file)
					}
					return nil
				})
			},
		},
		&cobra.Command{
			Use: "install <ds-id> <target-id>", Short: "Install a design system into an artifact", Args: cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
					result, err := service.Artifact(ctx, map[string]any{
						"action": "install_ds", "id": args[1], "designSystemId": args[0],
					})
					if err != nil {
						return err
					}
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

func designSystemFilesFromResult(value any) []string {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var result struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil
	}
	return result.Files
}
