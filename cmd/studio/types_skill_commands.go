package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/agent-studio/studio/internal/registry"
	"github.com/agent-studio/studio/internal/types"
	"github.com/spf13/cobra"
)

func newTypesCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "types", Short: "List and import artifact types"}
	command.AddCommand(&cobra.Command{Use: "list", Short: "List registered types", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		catalogue := registry.NewRegistry()
		if err := catalogue.LoadCustomTypes(options.home); err != nil {
			return err
		}
		specs := catalogue.Types()
		if options.json {
			return writeCommandJSON(cmd, map[string]any{"types": specs})
		}
		for _, spec := range specs {
			fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", spec.ID, spec.Name)
		}
		return nil
	}})
	var id, name string
	from := &cobra.Command{Use: "from <html-path>", Short: "Import saved Claude HTML as a custom type", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if id == "" {
			return fmt.Errorf("--id is required")
		}
		if err := registry.ImportClaudeHTML(args[0], filepath.Join(options.home, "custom-types"), id, name); err != nil {
			return err
		}
		catalogue := registry.NewRegistry()
		if err := catalogue.LoadCustomTypes(options.home); err != nil {
			return err
		}
		spec, ok := catalogue.Get(types.ArtifactTypeID(id))
		if !ok {
			return fmt.Errorf("imported type %q was not registered", id)
		}
		if options.json {
			return writeCommandJSON(cmd, map[string]any{"type": spec})
		}
		fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", spec.ID, spec.Name)
		return nil
	}}
	from.Flags().StringVar(&id, "id", "", "lowercase kebab-case custom type ID")
	from.Flags().StringVar(&name, "name", "", "display name")
	_ = from.MarkFlagRequired("id")
	command.AddCommand(from)
	return command
}

func newSkillCommand(options *globalOptions) *cobra.Command {
	var target, directory string
	command := &cobra.Command{
		Use: "skill", Short: "Install the Agent Studio agent skill",
	}
	install := &cobra.Command{
		Use: "install", Short: "Install skills/studio/SKILL.md", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			paths, err := installStudioSkill(target, directory)
			if err != nil {
				return err
			}
			if options.json {
				return writeCommandJSON(cmd, map[string]any{"installed": paths})
			}
			for _, path := range paths {
				fmt.Fprintln(cmd.OutOrStdout(), path)
			}
			return nil
		},
	}
	install.Flags().StringVar(&target, "target", "all", "claude, codex, cursor, or all")
	install.Flags().StringVar(&directory, "dir", "", "alternate skills root")
	command.AddCommand(install)
	return command
}

func installStudioSkill(target, directory string) ([]string, error) {
	if directory == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		directory = home
	}
	roots := map[string]string{}
	switch target {
	case "claude":
		roots["claude"] = filepath.Join(directory, ".claude", "skills")
	case "codex":
		roots["codex"] = filepath.Join(directory, ".codex", "skills")
	case "cursor":
		roots["cursor"] = filepath.Join(directory, ".cursor", "skills")
	case "all":
		roots["claude"] = filepath.Join(directory, ".claude", "skills")
		roots["codex"] = filepath.Join(directory, ".codex", "skills")
		roots["cursor"] = filepath.Join(directory, ".cursor", "skills")
	default:
		return nil, fmt.Errorf("unsupported skill target %q", target)
	}
	paths := make([]string, 0, len(roots))
	for _, name := range []string{"claude", "codex", "cursor"} {
		root, ok := roots[name]
		if !ok {
			continue
		}
		path := filepath.Join(root, "studio", "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte(studioSkill), 0o644); err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

const studioSkill = `---
name: studio
description: Create, inspect, edit, review, render, and export Agent Studio artifacts through the unified MCP tools or studio CLI.
---

# Agent Studio

Use the MCP tools **Artifact**, **ArtifactData**, and **ArtifactComments** when
available. They operate on the same local studio home as the CLI.

## Workflow

1. Use ` + "`Artifact`" + ` with ` + "`action: \"quickstart\"`" + ` to choose a type, then
   ` + "`action: \"create\"`" + ` with a title and optional ` + "`designSystemId`" + `.
2. Read the artifact with ` + "`action: \"get\"`" + ` to discover its marker and files.
3. Edit files with byte-preserving DC patches for .dc.html, or use
   ` + "`ArtifactData`" + ` for confined structured JSON.
4. Run ` + "`Artifact`" + ` ` + "`action: \"check\"`" + ` before delivery. Fix every error
   diagnostic; warnings should be reviewed.
5. Export with ` + "`action: \"export\"`" + ` and an appropriate format. Browser-backed
   PNG/PDF/MP4/GIF actions require a local Chrome/Chromium installation.

## Review queue

Add spatial, element, tab, cell, or timeline context with ` + "`ArtifactComments`" + `.
Use ` + "`action: \"pending\"`" + ` with the session ID to collect unresolved feedback,
reply through the tool, and resolve each comment after addressing it.

## CLI equivalents

` + "`studio types list`" + `, ` + "`studio create`" + `, ` + "`studio list`" + `,
` + "`studio open`" + `, ` + "`studio check`" + `, ` + "`studio data`" + `,
` + "`studio comments`" + `, and ` + "`studio export`" + ` mirror the MCP actions.
Pass ` + "`--json`" + ` for machine-readable output.
`
