package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/artifact-studio/studio/internal/client"
	"github.com/spf13/cobra"
)

type tokenListEntry struct {
	Name       string `json:"name"`
	Role       string `json:"role"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt"`
}

func tokensFromResult(value any) ([]tokenListEntry, error) {
	var tokens []tokenListEntry
	if err := decodeResultField(value, "tokens", "token list result", &tokens); err != nil {
		return nil, err
	}
	return tokens, nil
}

func createdTokenFromResult(value any) (name, role, token string, err error) {
	if err := decodeResultField(value, "name", "token create result", &name); err != nil {
		return "", "", "", err
	}
	if err := decodeResultField(value, "role", "token create result", &role); err != nil {
		return "", "", "", err
	}
	if err := decodeResultField(value, "token", "token create result", &token); err != nil {
		return "", "", "", err
	}
	return name, role, token, nil
}

func loginURLFromResult(value any) (string, error) {
	var linkURL string
	if err := decodeResultField(value, "url", "login link result", &linkURL); err != nil {
		return "", err
	}
	if strings.TrimSpace(linkURL) == "" {
		return "", fmt.Errorf("decode login link result: empty url")
	}
	return linkURL, nil
}

func newTokenCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{Use: "token", Short: "Manage API bearer tokens"}

	var role string
	createCmd := &cobra.Command{
		Use: "create <name>", Short: "Create a new bearer token", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.CreateToken(ctx, args[0], role)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				name, tokRole, secret, err := createdTokenFromResult(result)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s\t%s\t%s\n", name, tokRole, secret)
				return nil
			})
		},
	}
	createCmd.Flags().StringVar(&role, "role", "agent", "token role: agent or admin")

	var includeRevoked bool
	listCmd := &cobra.Command{
		Use: "list", Short: "List bearer tokens", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.ListTokens(ctx, includeRevoked)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				tokens, err := tokensFromResult(result)
				if err != nil {
					return err
				}
				for _, tok := range tokens {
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
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.RevokeToken(ctx, args[0])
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
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.CreateLoginLink(ctx, next)
				if err != nil {
					return err
				}
				linkURL, err := loginURLFromResult(result)
				if err != nil {
					return err
				}
				if !noOpen {
					if err := c.OpenBrowser(linkURL); err != nil {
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
