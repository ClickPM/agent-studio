package main

import (
	"context"
	"encoding/json"
	"fmt"

	mcpservice "github.com/agent-studio/studio/internal/mcp"
	"github.com/spf13/cobra"
)

func newTokenCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "token", Short: "Manage API bearer tokens"}

	var role string
	createCmd := &cobra.Command{
		Use: "create <name>", Short: "Create a new bearer token", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.CreateToken(ctx, args[0], role)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", result["name"], result["role"], result["token"])
				return nil
			})
		},
	}
	createCmd.Flags().StringVar(&role, "role", "agent", "token role: agent or admin")

	var includeRevoked bool
	listCmd := &cobra.Command{
		Use: "list", Short: "List bearer tokens", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.ListTokens(ctx, includeRevoked)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				data, _ := json.Marshal(result)
				var wrapper struct {
					Tokens []struct {
						Name       string `json:"name"`
						Role       string `json:"role"`
						CreatedAt  string `json:"createdAt"`
						LastUsedAt string `json:"lastUsedAt"`
					} `json:"tokens"`
				}
				_ = json.Unmarshal(data, &wrapper)
				for _, tok := range wrapper.Tokens {
					fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", tok.Name, tok.Role, tok.CreatedAt)
				}
				return nil
			})
		},
	}
	listCmd.Flags().BoolVar(&includeRevoked, "include-revoked", false, "include revoked tokens")

	revokeCmd := &cobra.Command{
		Use: "revoke <name>", Short: "Revoke an active bearer token", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.RevokeToken(ctx, args[0])
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintf(cmd.OutOrStdout(), "revoked %s\n", args[0])
				return nil
			})
		},
	}

	command.AddCommand(createCmd, listCmd, revokeCmd)
	return command
}

func newLoginCommand(options *globalOptions) *cobra.Command {
	var noOpen bool
	var next string
	command := &cobra.Command{
		Use: "login", Short: "Create (and optionally open) a single-use browser login link", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withMCPService(cmd.Context(), options, func(ctx context.Context, service *mcpservice.Server) error {
				result, err := service.CreateLoginLink(ctx, next)
				if err != nil {
					return err
				}
				linkURL, _ := result["url"].(string)
				if !noOpen && linkURL != "" {
					if err := openCommandBrowser(linkURL); err != nil {
						fmt.Fprintln(cmd.ErrOrStderr(), "could not open system browser:", err)
					}
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				fmt.Fprintln(cmd.OutOrStdout(), linkURL)
				return nil
			})
		},
	}
	command.Flags().BoolVar(&noOpen, "no-open", false, "print the login link without opening a browser")
	command.Flags().StringVar(&next, "next", "/", "workbench path to redirect to after login")
	return command
}
