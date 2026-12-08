package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/artifact-studio/studio/internal/client"
	"github.com/artifact-studio/studio/internal/types"
	"github.com/spf13/cobra"
)

func newCreateCommand(options *globalOptions) *cobra.Command {
	var title, ds, project string
	command := &cobra.Command{
		Use: "create <type>", Short: "Create an artifact", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.CreateArtifact(ctx, project, args[0], title, ds)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				artifact, err := artifactFromResult(result)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", artifact.ID, artifact.Type, artifact.Title)
				return nil
			})
		},
	}
	command.Flags().StringVar(&title, "title", "", "artifact title")
	command.Flags().StringVar(&project, "project", "", "target project ID or slug")
	command.Flags().StringVar(&ds, "ds", "", "design-system artifact ID")
	return command
}

func newPublishCommand(options *globalOptions) *cobra.Command {
	var typeID, dir, project, title, message, ds string
	var baseVersion int
	var replaceAll, noCheck, preferEmbedded bool
	command := &cobra.Command{
		Use:   "publish [<id>]",
		Short: "Publish a directory as a new artifact or a new version of an existing artifact",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var artifactID string
			if len(args) == 1 {
				artifactID = strings.TrimSpace(args[0])
			}
			var basePtr *int
			if cmd.Flags().Changed("base-version") {
				basePtr = &baseVersion
			}
			var checkPtr *bool
			if noCheck {
				v := false
				checkPtr = &v
			}
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.PublishDirectory(ctx, client.PublishDirOptions{
					ArtifactID:     artifactID,
					Project:        project,
					Type:           typeID,
					Title:          title,
					DesignSystemID: ds,
					Dir:            dir,
					Message:        message,
					BaseVersion:    basePtr,
					ReplaceAll:     replaceAll,
					Check:          checkPtr,
					PreferEmbedded: preferEmbedded,
				})
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				artifact, err := artifactFromResult(result)
				if err != nil {
					return err
				}
				verNum, err := versionNumberFromResult(result)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tv%d\t%s\n", artifact.ID, verNum, artifact.Title)
				return nil
			})
		},
	}
	command.Flags().StringVar(&typeID, "type", "", "artifact type ID (required when creating)")
	command.Flags().StringVar(&dir, "dir", "", "local directory to publish (required)")
	command.Flags().StringVar(&project, "project", "", "target project ID or slug")
	command.Flags().StringVar(&title, "title", "", "artifact title")
	command.Flags().StringVar(&ds, "ds", "", "design-system artifact ID")
	command.Flags().StringVar(&message, "message", "", "version commit message")
	command.Flags().IntVar(&baseVersion, "base-version", 0, "expected current version for optimistic locking")
	command.Flags().BoolVar(&replaceAll, "replace-all", false, "replace entire manifest with directory contents")
	command.Flags().BoolVar(&noCheck, "no-check", false, "skip conformance check")
	command.Flags().BoolVar(&preferEmbedded, "prefer-embedded", false, "prefer embedded presentation")
	_ = command.MarkFlagRequired("dir")
	return command
}

func newListCommand(options *globalOptions) *cobra.Command {
	var project, typeID, query string
	var includeDeleted bool
	var limit int
	command := &cobra.Command{
		Use: "list", Short: "List artifacts", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.ListArtifacts(ctx, project, typeID, query, includeDeleted, limit)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				artifacts, err := artifactsFromResult(result)
				if err != nil {
					return err
				}
				for _, artifact := range artifacts {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", artifact.ID, artifact.Type, artifact.Title)
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&project, "project", "", "filter by project ID or slug")
	command.Flags().StringVar(&typeID, "type", "", "filter by artifact type")
	command.Flags().StringVar(&query, "query", "", "filter by title substring")
	command.Flags().BoolVar(&includeDeleted, "include-deleted", false, "include soft-deleted artifacts")
	command.Flags().IntVar(&limit, "limit", 0, "maximum results to return")
	return command
}

func newOpenCommand(options *globalOptions) *cobra.Command {
	var preferEmbedded bool
	command := &cobra.Command{
		Use: "open <id>", Short: "Open an artifact in the workbench", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.OpenArtifact(ctx, args[0], preferEmbedded)
				if err != nil {
					return err
				}
				if !preferEmbedded {
					if presented, ok := result["presented"].(map[string]any); ok {
						mode, _ := presented["mode"].(string)
						clientCount, _ := presented["clientCount"].(float64)
						if mode == "none" && clientCount == 0 {
							target, _ := presented["loginUrl"].(string)
							if target == "" {
								target, _ = result["viewUrl"].(string)
							}
							if target != "" {
								if openErr := c.OpenBrowser(target); openErr != nil {
									fmt.Fprintln(cmd.ErrOrStderr(), "could not open system browser:", openErr)
								}
							}
						}
					}
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintln(cmd.OutOrStdout(), result["viewUrl"])
				return nil
			})
		},
	}
	command.Flags().BoolVar(&preferEmbedded, "prefer-embedded", false, "return the embedded URL without opening a system browser")
	return command
}

func newCheckCommand(options *globalOptions) *cobra.Command {
	var versionNum int
	command := &cobra.Command{
		Use: "check <id>", Short: "Run artifact conformance checks", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.CheckArtifact(ctx, args[0], versionNum)
				if err != nil {
					return err
				}
				if options.json {
					if err := writeCommandJSON(cmd, result); err != nil {
						return err
					}
				} else {
					diagnostics, err := diagnosticsFromResult(result)
					if err != nil {
						return err
					}
					for _, diagnostic := range diagnostics {
						fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s: %s\n", diagnostic.Severity, diagnostic.File, diagnostic.Code, diagnostic.Message)
					}
					if result["passed"] == true {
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
	command.Flags().IntVar(&versionNum, "version", 0, "check a specific historical version")
	return command
}

func newHistoryCommand(options *globalOptions) *cobra.Command {
	var limit, before, fromVer, toVer int
	command := &cobra.Command{
		Use: "history <id>", Short: "Show version history (and optional diff) for an artifact", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.History(ctx, args[0], limit, before, fromVer, toVer)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				versions, err := historyVersionsFromResult(result)
				if err != nil {
					return err
				}
				for _, v := range versions {
					fmt.Fprintf(cmd.OutOrStdout(), "v%d\t%s\t%s\t%s\t%s\n", v.Number, v.Kind, v.TokenName, v.AgentLabel, v.Message)
				}
				return nil
			})
		},
	}
	command.Flags().IntVar(&limit, "limit", 0, "maximum versions to return")
	command.Flags().IntVar(&before, "before", 0, "return versions strictly older than this version number")
	command.Flags().IntVar(&fromVer, "from", 0, "base version for diff")
	command.Flags().IntVar(&toVer, "to", 0, "target version for diff")
	return command
}

func newRollbackCommand(options *globalOptions) *cobra.Command {
	var baseVersion int
	var message string
	command := &cobra.Command{
		Use: "rollback <id> <version>", Short: "Restore an artifact to an earlier version", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			toVersion, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(args[1]), "v"))
			if err != nil || toVersion < 1 {
				return fmt.Errorf("version must be a positive integer")
			}
			var basePtr *int
			if cmd.Flags().Changed("base-version") {
				basePtr = &baseVersion
			}
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.Rollback(ctx, args[0], toVersion, basePtr, message)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				verNum, err := versionNumberFromResult(result)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\tv%d\trestored from v%d\n", args[0], verNum, toVersion)
				return nil
			})
		},
	}
	command.Flags().IntVar(&baseVersion, "base-version", 0, "expected current version for optimistic locking")
	command.Flags().StringVar(&message, "message", "", "rollback message")
	return command
}

func newProjectCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "project", Short: "Manage Artifact Studio projects"}

	listCmd := &cobra.Command{
		Use: "list", Short: "List projects", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.ListProjects(ctx)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				projects, err := projectsFromResult(result)
				if err != nil {
					return err
				}
				for _, p := range projects {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%d\n", p.Slug, p.Name, p.ArtifactCount)
				}
				return nil
			})
		},
	}

	var nameFlag, slug, description, ds string
	createCmd := &cobra.Command{
		Use: "create [<name>]", Short: "Create a project", Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := strings.TrimSpace(nameFlag)
			if len(args) == 1 && name == "" {
				name = strings.TrimSpace(args[0])
			}
			if name == "" {
				return fmt.Errorf("project name is required")
			}
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.CreateProject(ctx, name, slug, description, ds)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				project, err := projectFromResult(result)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", project.ID, project.Slug, project.Name)
				return nil
			})
		},
	}
	createCmd.Flags().StringVar(&nameFlag, "name", "", "project name")
	createCmd.Flags().StringVar(&slug, "slug", "", "optional project slug")
	createCmd.Flags().StringVar(&description, "description", "", "project description")
	createCmd.Flags().StringVar(&ds, "ds", "", "default design-system artifact ID")

	command.AddCommand(listCmd, createCmd)
	return command
}

func newTasteCommand(options *globalOptions) *cobra.Command {
	var apply, output string
	command := &cobra.Command{
		Use: "taste <url>", Short: "Extract design tokens from a rendered page", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.Taste(ctx, args[0], apply)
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
	var output, relPath, theme string
	var width, height int
	command := &cobra.Command{
		Use: "snapshot <id>", Short: "Capture an artifact PNG", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.Snapshot(ctx, args[0], relPath, width, height, theme)
				if err != nil {
					return err
				}
				if output != "" {
					dlURL, _ := result["downloadUrl"].(string)
					if _, err := c.DownloadURLToFile(ctx, dlURL, output); err != nil {
						return err
					}
					result["path"] = output
					result["savedTo"] = output
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				if p, _ := result["path"].(string); p != "" {
					fmt.Fprintln(cmd.OutOrStdout(), p)
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), result["downloadUrl"])
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&output, "out", "", "download the PNG to this local path")
	command.Flags().StringVar(&relPath, "path", "", "optional entry file path")
	command.Flags().IntVar(&width, "width", 0, "viewport width")
	command.Flags().IntVar(&height, "height", 0, "viewport height")
	command.Flags().StringVar(&theme, "theme", "", "theme query value")
	return command
}

func newExportCommand(options *globalOptions) *cobra.Command {
	var format, output, theme, sheetName string
	var width, height, fps int
	var duration float64
	var landscape bool
	command := &cobra.Command{
		Use: "export <id>", Short: "Export an artifact", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.Export(ctx, args[0], format, width, height, fps, duration, theme, landscape, sheetName)
				if err != nil {
					return err
				}
				if output != "" {
					dlURL, _ := result["downloadUrl"].(string)
					if _, err := c.DownloadURLToFile(ctx, dlURL, output); err != nil {
						return err
					}
					result["path"] = output
					result["savedTo"] = output
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				if p, _ := result["path"].(string); p != "" {
					fmt.Fprintln(cmd.OutOrStdout(), p)
				} else {
					fmt.Fprintln(cmd.OutOrStdout(), result["downloadUrl"])
				}
				return nil
			})
		},
	}
	command.Flags().StringVar(&format, "format", "", "export format (required)")
	command.Flags().StringVar(&output, "out", "", "download export to this local file path")
	command.Flags().IntVar(&width, "width", 0, "render width")
	command.Flags().IntVar(&height, "height", 0, "render height")
	command.Flags().IntVar(&fps, "fps", 0, "motion frames per second")
	command.Flags().Float64Var(&duration, "duration", 0, "motion duration in seconds")
	command.Flags().StringVar(&theme, "theme", "", "theme query value")
	command.Flags().BoolVar(&landscape, "landscape", false, "landscape PDF layout")
	command.Flags().StringVar(&sheetName, "sheet-name", "", "spreadsheet sheet name")
	_ = command.MarkFlagRequired("format")
	return command
}

type historyVersionSummary struct {
	Number     int    `json:"number"`
	Kind       string `json:"kind"`
	TokenName  string `json:"tokenName"`
	AgentLabel string `json:"agentLabel"`
	Message    string `json:"message"`
}

func decodeResultField(value any, field, contextName string, out any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("decode %s: %w", contextName, err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return fmt.Errorf("decode %s: %w", contextName, err)
	}
	if obj == nil {
		return fmt.Errorf("decode %s: expected JSON object", contextName)
	}
	raw, ok := obj[field]
	if !ok {
		return fmt.Errorf("decode %s: missing %s", contextName, field)
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return fmt.Errorf("decode %s: %s is null", contextName, field)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode %s %s: %w", contextName, field, err)
	}
	return nil
}

func artifactFromResult(value any) (types.Artifact, error) {
	var artifact types.Artifact
	if err := decodeResultField(value, "artifact", "artifact result", &artifact); err != nil {
		return types.Artifact{}, err
	}
	if strings.TrimSpace(artifact.ID) == "" {
		return types.Artifact{}, fmt.Errorf("decode artifact result: missing artifact id")
	}
	return artifact, nil
}

func versionNumberFromResult(value any) (int, error) {
	var versionObj map[string]json.RawMessage
	if err := decodeResultField(value, "version", "version result", &versionObj); err != nil {
		return 0, err
	}
	raw, ok := versionObj["number"]
	if !ok {
		return 0, fmt.Errorf("decode version result: missing version.number")
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, fmt.Errorf("decode version result: version.number is null")
	}
	var num int
	if err := json.Unmarshal(raw, &num); err != nil {
		return 0, fmt.Errorf("decode version result number: %w", err)
	}
	if num < 1 {
		return 0, fmt.Errorf("decode version result: invalid version number %d", num)
	}
	return num, nil
}

func artifactsFromResult(value any) ([]types.Artifact, error) {
	var artifacts []types.Artifact
	if err := decodeResultField(value, "artifacts", "artifact list result", &artifacts); err != nil {
		return nil, err
	}
	return artifacts, nil
}

func diagnosticsFromResult(value any) ([]types.Diagnostic, error) {
	var diagnostics []types.Diagnostic
	if err := decodeResultField(value, "diagnostics", "check result", &diagnostics); err != nil {
		return nil, err
	}
	return diagnostics, nil
}

func historyVersionsFromResult(value any) ([]historyVersionSummary, error) {
	var versions []historyVersionSummary
	if err := decodeResultField(value, "versions", "history result", &versions); err != nil {
		return nil, err
	}
	return versions, nil
}

func projectsFromResult(value any) ([]types.Project, error) {
	var projects []types.Project
	if err := decodeResultField(value, "projects", "project list result", &projects); err != nil {
		return nil, err
	}
	return projects, nil
}

func projectFromResult(value any) (types.Project, error) {
	var project types.Project
	if err := decodeResultField(value, "project", "project result", &project); err != nil {
		return types.Project{}, err
	}
	if strings.TrimSpace(project.ID) == "" && strings.TrimSpace(project.Slug) == "" {
		return types.Project{}, fmt.Errorf("decode project result: missing project id/slug")
	}
	return project, nil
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
