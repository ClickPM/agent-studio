package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	mcpservice "github.com/agent-studio/studio/internal/mcp"
	"github.com/agent-studio/studio/internal/types"
	"github.com/spf13/cobra"
)

func newCreateCommand(options *globalOptions) *cobra.Command {
	var title, ds string
	command := &cobra.Command{
		Use: "create <type>", Short: "Create an artifact", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.Artifact(ctx, map[string]any{"action": "create", "type": args[0], "title": title, "designSystemId": ds})
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				artifact := artifactFromResult(result)
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", artifact.ID, artifact.Type, artifact.Title)
				return nil
			})
		},
	}
	command.Flags().StringVar(&title, "title", "", "artifact title")
	command.Flags().StringVar(&ds, "ds", "", "design-system artifact ID")
	return command
}

func newListCommand(options *globalOptions) *cobra.Command {
	var typeID string
	command := &cobra.Command{
		Use: "list", Short: "List artifacts", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.Artifact(ctx, map[string]any{"action": "list", "type": typeID})
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				for _, artifact := range artifactsFromResult(result) {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", artifact.ID, artifact.Type, artifact.Title)
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&typeID, "type", "", "filter by artifact type")
	return command
}

func newOpenCommand(options *globalOptions) *cobra.Command {
	var preferEmbedded bool
	command := &cobra.Command{
		Use: "open <id>", Short: "Open an artifact in the workbench", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.Artifact(ctx, map[string]any{"action": "open", "id": args[0], "preferEmbedded": preferEmbedded})
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintln(cmd.OutOrStdout(), result.(map[string]any)["view_url"])
				return nil
			})
		},
	}
	command.Flags().BoolVar(&preferEmbedded, "prefer-embedded", false, "return the embedded URL without opening a system browser")
	return command
}

func newCheckCommand(options *globalOptions) *cobra.Command {
	return &cobra.Command{
		Use: "check <id>", Short: "Run artifact conformance checks", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.Artifact(ctx, map[string]any{"action": "check", "id": args[0]})
				if err != nil {
					return err
				}
				if options.json {
					if err := writeCommandJSON(cmd, result); err != nil {
						return err
					}
				} else {
					for _, diagnostic := range diagnosticsFromResult(result) {
						fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s: %s\n", diagnostic.Severity, diagnostic.File, diagnostic.Code, diagnostic.Message)
					}
					if m, ok := result.(map[string]any); ok && m["passed"] == true {
						fmt.Fprintln(cmd.OutOrStdout(), "passed")
					}
				}
				count, err := errorCountFromResult(result)
				if err != nil {
					return err
				}
				if count > 0 {
					return fmt.Errorf("conformance failed with %d error(s)", count)
				}
				return nil
			})
		},
	}
}

func newTasteCommand(options *globalOptions) *cobra.Command {
	var apply, output string
	command := &cobra.Command{
		Use: "taste <url>", Short: "Extract design tokens from a rendered page", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.TasteURL(ctx, args[0], apply)
				if err != nil {
					return err
				}
				if output != "" {
					if err := writeJSONFile(output, result); err != nil {
						return err
					}
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintln(cmd.OutOrStdout(), "taste profile extracted")
				return nil
			})
		},
	}
	command.Flags().StringVar(&apply, "apply", "", "apply generated tokens to this design-system artifact ID")
	command.Flags().StringVar(&output, "out", "", "write profile and tokens JSON to this file")
	return command
}

func newSnapshotCommand(options *globalOptions) *cobra.Command {
	var output string
	var width, height int
	var theme string
	command := &cobra.Command{
		Use: "snapshot <id>", Short: "Capture an artifact PNG", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.Artifact(ctx, map[string]any{"action": "snapshot", "id": args[0], "width": width, "height": height, "theme": theme})
				if err != nil {
					return err
				}
				path, _ := result.(map[string]any)["path"].(string)
				if output != "" && path != "" {
					if err := copyFile(path, output); err != nil {
						return err
					}
					path = output
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintln(cmd.OutOrStdout(), path)
				return nil
			})
		},
	}
	command.Flags().StringVar(&output, "out", "", "copy the PNG to this path")
	command.Flags().IntVar(&width, "width", 0, "viewport width")
	command.Flags().IntVar(&height, "height", 0, "viewport height")
	command.Flags().StringVar(&theme, "theme", "", "theme query value")
	return command
}

func newExportCommand(options *globalOptions) *cobra.Command {
	var format, output, theme string
	var width, height, fps int
	var duration float64
	command := &cobra.Command{
		Use: "export <id>", Short: "Export an artifact", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.Artifact(ctx, map[string]any{
					"action": "export", "id": args[0], "format": format, "outputPath": output,
					"width": width, "height": height, "fps": fps, "durationSec": duration, "theme": theme,
				})
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintln(cmd.OutOrStdout(), result.(map[string]any)["path"])
				return nil
			})
		},
	}
	command.Flags().StringVar(&format, "format", "", "export format (required)")
	command.Flags().StringVar(&output, "out", "", "output file or directory")
	command.Flags().IntVar(&width, "width", 0, "render width")
	command.Flags().IntVar(&height, "height", 0, "render height")
	command.Flags().IntVar(&fps, "fps", 0, "motion frames per second")
	command.Flags().Float64Var(&duration, "duration", 0, "motion duration in seconds")
	command.Flags().StringVar(&theme, "theme", "", "theme query value")
	_ = command.MarkFlagRequired("format")
	return command
}

func artifactFromResult(value any) types.Artifact {
	data, _ := json.Marshal(value)
	var wrapper struct {
		Artifact types.Artifact `json:"artifact"`
	}
	_ = json.Unmarshal(data, &wrapper)
	return wrapper.Artifact
}

func artifactsFromResult(value any) []types.Artifact {
	data, _ := json.Marshal(value)
	var wrapper struct {
		Artifacts []types.Artifact `json:"artifacts"`
	}
	_ = json.Unmarshal(data, &wrapper)
	return wrapper.Artifacts
}

func diagnosticsFromResult(value any) []types.Diagnostic {
	data, _ := json.Marshal(value)
	var wrapper struct {
		Diagnostics []types.Diagnostic `json:"diagnostics"`
	}
	_ = json.Unmarshal(data, &wrapper)
	return wrapper.Diagnostics
}

func errorCountFromResult(value any) (int, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return 0, fmt.Errorf("decode check result: %w", err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return 0, fmt.Errorf("decode check result: %w", err)
	}
	if obj == nil {
		return 0, fmt.Errorf("decode check result: expected JSON object")
	}
	raw, ok := obj["errorCount"]
	if !ok {
		return 0, fmt.Errorf("decode check result: missing errorCount")
	}
	var count *int
	if err := json.Unmarshal(raw, &count); err != nil {
		return 0, fmt.Errorf("decode check result errorCount: %w", err)
	}
	if count == nil {
		return 0, fmt.Errorf("decode check result: errorCount is null")
	}
	if *count < 0 {
		return 0, fmt.Errorf("decode check result: negative errorCount %d", *count)
	}
	return *count, nil
}

func writeCommandJSON(cmd *cobra.Command, value any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func writeJSONFile(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func copyFile(source, destination string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	return os.WriteFile(destination, data, 0o644)
}
