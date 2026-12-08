package main

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/artifact-studio/studio/internal/client"
	"github.com/spf13/cobra"
)

func newDataCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "data", Short: "Read and mutate artifact JSON data"}
	command.AddCommand(
		&cobra.Command{Use: "get <id> [path]", Short: "Get a JSON value", Args: cobra.RangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.GetData(ctx, args[0], argumentAt(args, 1))
				if err != nil {
					return err
				}
				return writeCommandJSON(cmd, result)
			})
		}},
		&cobra.Command{Use: "list <id> [path]", Short: "List a JSON directory", Args: cobra.RangeArgs(1, 2), RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.ListData(ctx, args[0], argumentAt(args, 1))
				if err != nil {
					return err
				}
				return writeCommandJSON(cmd, result)
			})
		}},
		&cobra.Command{Use: "set <id> <path> <json-value>", Short: "Set a JSON value", Args: cobra.ExactArgs(3), RunE: func(cmd *cobra.Command, args []string) error {
			value, err := parseJSONArgument(args[2])
			if err != nil {
				return err
			}
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.SetData(ctx, args[0], args[1], value)
				if err != nil {
					return err
				}
				return writeCommandJSON(cmd, result)
			})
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
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.PatchData(ctx, args[0], args[1], patch)
				if err != nil {
					return err
				}
				return writeCommandJSON(cmd, result)
			})
		}},
		&cobra.Command{Use: "delete <id> <path>", Short: "Delete a JSON file", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.DeleteData(ctx, args[0], args[1])
				if err != nil {
					return err
				}
				return writeCommandJSON(cmd, result)
			})
		}},
	)
	return command
}

func newCommentsCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "comments", Short: "Manage artifact review comments"}

	var includeResolved bool
	list := &cobra.Command{Use: "list <id>", Short: "List comments", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
			result, err := c.ListComments(ctx, args[0], includeResolved)
			if err != nil {
				return err
			}
			return writeCommandJSON(cmd, result)
		})
	}}
	list.Flags().BoolVar(&includeResolved, "include-resolved", false, "include resolved comments")

	var addAuthor, addBody, addAnchor string
	add := &cobra.Command{Use: "add <id>", Short: "Add a comment", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		anchorValue, err := parseJSONArgument(addAnchor)
		if err != nil {
			return err
		}
		cfg := options.clientConfig()
		if addAuthor != "" && cmd.Flags().Changed("author") {
			cfg.AgentLabel = addAuthor
		}
		c, err := client.New(cfg)
		if err != nil {
			return err
		}
		result, err := c.AddComment(cmd.Context(), args[0], addBody, anchorValue)
		if err != nil {
			return err
		}
		return writeCommandJSON(cmd, result)
	}}
	add.Flags().StringVar(&addAuthor, "author", "", "comment author label")
	add.Flags().StringVar(&addBody, "body", "", "comment body")
	add.Flags().StringVar(&addAnchor, "anchor", "", "comment anchor JSON")
	_ = add.MarkFlagRequired("body")

	var replyAuthor, replyBody, replyAnchor string
	reply := &cobra.Command{Use: "reply <id> <comment-id>", Short: "Reply to a comment", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		anchorValue, err := parseJSONArgument(replyAnchor)
		if err != nil {
			return err
		}
		cfg := options.clientConfig()
		if replyAuthor != "" && cmd.Flags().Changed("author") {
			cfg.AgentLabel = replyAuthor
		}
		c, err := client.New(cfg)
		if err != nil {
			return err
		}
		result, err := c.ReplyComment(cmd.Context(), args[0], args[1], replyBody, anchorValue)
		if err != nil {
			return err
		}
		return writeCommandJSON(cmd, result)
	}}
	reply.Flags().StringVar(&replyAuthor, "author", "", "comment author label")
	reply.Flags().StringVar(&replyBody, "body", "", "reply body")
	reply.Flags().StringVar(&replyAnchor, "anchor", "", "comment anchor JSON")
	_ = reply.MarkFlagRequired("body")

	resolve := &cobra.Command{Use: "resolve <id> <comment-id>", Short: "Resolve a comment", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
			result, err := c.ResolveComment(ctx, args[0], args[1])
			if err != nil {
				return err
			}
			return writeCommandJSON(cmd, result)
		})
	}}

	var pendingProject, pendingArtifact string
	pending := &cobra.Command{Use: "pending", Short: "List open review comments", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
			result, err := c.PendingComments(ctx, pendingProject, pendingArtifact)
			if err != nil {
				return err
			}
			return writeCommandJSON(cmd, result)
		})
	}}
	pending.Flags().StringVar(&pendingProject, "project", "", "filter by project ID or slug")
	pending.Flags().StringVar(&pendingArtifact, "artifact", "", "filter by artifact ID")

	command.AddCommand(list, add, reply, resolve, pending)
	return command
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
