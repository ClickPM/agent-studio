package main

import (
	"context"
	"encoding/json"
	"fmt"

	mcpservice "github.com/agent-studio/studio/internal/mcp"
	"github.com/spf13/cobra"
)

func newDataCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "data", Short: "Read and mutate artifact JSON data"}
	command.AddCommand(
		&cobra.Command{Use: "get <id> [path]", Short: "Get a JSON value", Args: cobra.RangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
			path := argumentAt(args, 1)
			return runDataAction(cmd, options, map[string]any{"action": "get", "id": args[0], "path": path})
		}},
		&cobra.Command{Use: "list <id> [path]", Short: "List a JSON directory", Args: cobra.RangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
			return runDataAction(cmd, options, map[string]any{"action": "list", "id": args[0], "path": argumentAt(args, 1)})
		}},
		&cobra.Command{Use: "set <id> <path> <json-value>", Short: "Set a JSON value", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
			value, err := parseJSONArgument(args[2])
			if err != nil {
				return err
			}
			return runDataAction(cmd, options, map[string]any{"action": "set", "id": args[0], "path": args[1], "value": value})
		}},
		&cobra.Command{Use: "patch <id> <path> <json-patch>", Short: "Apply a JSON merge patch", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
			value, err := parseJSONArgument(args[2])
			if err != nil {
				return err
			}
			patch, ok := value.(map[string]any)
			if !ok {
				return fmt.Errorf("patch must be a JSON object")
			}
			return runDataAction(cmd, options, map[string]any{"action": "patch", "id": args[0], "path": args[1], "patch": patch})
		}},
		&cobra.Command{Use: "delete <id> <path>", Short: "Delete a JSON file", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
			return runDataAction(cmd, options, map[string]any{"action": "delete", "id": args[0], "path": args[1]})
		}},
	)
	return command
}

func runDataAction(cmd *cobra.Command, options *globalOptions, args map[string]any) error {
	return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
		result, err := service.ArtifactData(ctx, args)
		if err != nil {
			return err
		}
		return writeCommandJSON(cmd, result)
	})
}

func newCommentsCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "comments", Short: "Manage artifact review comments"}
	var includeResolved bool
	list := &cobra.Command{Use: "list <id>", Short: "List comments", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return runCommentAction(cmd, options, map[string]any{"action": "list", "id": args[0], "includeResolved": includeResolved})
	}}
	list.Flags().BoolVar(&includeResolved, "include-resolved", false, "include resolved comments")
	var author, body, anchor string
	add := &cobra.Command{Use: "add <id>", Short: "Add a comment", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		anchorValue, err := parseJSONArgument(anchor)
		if err != nil {
			return err
		}
		return runCommentAction(cmd, options, map[string]any{"action": "add", "id": args[0], "author": author, "body": body, "anchor": anchorValue})
	}}
	add.Flags().StringVar(&author, "author", "user", "comment author")
	add.Flags().StringVar(&body, "body", "", "comment body")
	add.Flags().StringVar(&anchor, "anchor", "", "comment anchor JSON")
	_ = add.MarkFlagRequired("body")
	reply := &cobra.Command{Use: "reply <id> <comment-id>", Short: "Reply to a comment", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		anchorValue, err := parseJSONArgument(anchor)
		if err != nil {
			return err
		}
		return runCommentAction(cmd, options, map[string]any{"action": "reply", "id": args[0], "commentId": args[1], "author": author, "body": body, "anchor": anchorValue})
	}}
	reply.Flags().StringVar(&author, "author", "user", "comment author")
	reply.Flags().StringVar(&body, "body", "", "reply body")
	reply.Flags().StringVar(&anchor, "anchor", "", "comment anchor JSON")
	_ = reply.MarkFlagRequired("body")
	resolve := &cobra.Command{Use: "resolve <id> <comment-id>", Short: "Resolve a comment", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return runCommentAction(cmd, options, map[string]any{"action": "resolve", "id": args[0], "commentId": args[1]})
	}}
	command.AddCommand(list, add, reply, resolve)
	return command
}

func runCommentAction(cmd *cobra.Command, options *globalOptions, args map[string]any) error {
	return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
		result, err := service.ArtifactComments(ctx, args)
		if err != nil {
			return err
		}
		return writeCommandJSON(cmd, result)
	})
}

func argumentAt(args []string, index int) string {
	if len(args) > index {
		return args[index]
	}
	return ""
}

func parseJSONArgument(value string) (any, error) {
	if value == "" {
		return nil, nil
	}
	var result any
	if err := json.Unmarshal([]byte(value), &result); err != nil {
		return nil, fmt.Errorf("invalid JSON argument: %w", err)
	}
	return result, nil
}
