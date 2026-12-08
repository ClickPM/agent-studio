package main

import (
	"context"
	"fmt"

	"github.com/artifact-studio/studio/internal/client"
	"github.com/spf13/cobra"
)

func newShareCommand(options *globalOptions) *cobra.Command {
	shareCmd := &cobra.Command{
		Use:   "share",
		Short: "Create, list, and revoke read-only share links for an artifact",
	}

	var expiresInHours int
	var label string
	var kind string
	createCmd := &cobra.Command{
		Use:   "create <id>",
		Short: "Create a read-only share link for an artifact",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var expPtr *int
			if cmd.Flags().Changed("expires-in-hours") {
				expPtr = &expiresInHours
			}
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.CreateShare(ctx, args[0], expPtr, label, kind)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				shareURL, _ := result["url"].(string)
				shareObj, _ := result["share"].(map[string]any)
				shareID, _ := shareObj["id"].(string)
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\n", shareID, shareURL)
				return nil
			})
		},
	}
	createCmd.Flags().IntVar(&expiresInHours, "expires-in-hours", 0, "optional expiry duration in hours (1..8760)")
	createCmd.Flags().StringVar(&label, "label", "", "optional label (up to 80 characters)")
	createCmd.Flags().StringVar(&kind, "kind", "", "share kind: view (default) or agent")

	listCmd := &cobra.Command{
		Use:   "list <id>",
		Short: "List share links for an artifact",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.ListShares(ctx, args[0])
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				shares, _ := result["shares"].([]any)
				for _, item := range shares {
					s, ok := item.(map[string]any)
					if !ok {
						continue
					}
					id, _ := s["id"].(string)
					hint, _ := s["tokenHint"].(string)
					lbl, _ := s["label"].(string)
					active, _ := s["active"].(bool)
					status := "inactive"
					if active {
						status = "active"
					}
					kindVal, _ := s["kind"].(string)
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t...%s\t%s\t%s\t%s\n", id, hint, status, kindVal, lbl)
				}
				return nil
			})
		},
	}

	revokeCmd := &cobra.Command{
		Use:   "revoke <id> <shareId>",
		Short: "Revoke a share link",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.RevokeShare(ctx, args[0], args[1])
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "revoked\t%s\n", args[1])
				return nil
			})
		},
	}

	shareCmd.AddCommand(createCmd, listCmd, revokeCmd)
	return shareCmd
}
