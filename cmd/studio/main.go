package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/agent-studio/studio/internal/client"
	"github.com/spf13/cobra"
)

const version = "0.1.0"

type globalOptions struct {
	home      string
	addr      string
	server    string
	token     string
	tokenFile string
	json      bool
}

func defaultHome() string {
	if value := strings.TrimSpace(os.Getenv("STUDIO_HOME")); value != "" {
		return value
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".agent-studio"
	}
	return filepath.Join(home, ".agent-studio")
}

func newRootCommand() *cobra.Command {
	options := &globalOptions{}
	root := &cobra.Command{
		Use:           "studio",
		Short:         "Agent Studio local/remote artifact workbench daemon and MCP server",
		Version:       version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&options.home, "home", defaultHome(), "studio home directory")
	root.PersistentFlags().StringVar(&options.addr, "addr", "127.0.0.1:4810", "daemon listen address")
	root.PersistentFlags().StringVar(&options.server, "server", "", "daemon base URL (overrides --addr)")
	root.PersistentFlags().StringVar(&options.token, "token", "", "bearer token for daemon authentication")
	root.PersistentFlags().StringVar(&options.tokenFile, "token-file", "", "file containing bearer token")
	root.PersistentFlags().BoolVar(&options.json, "json", false, "emit machine-readable JSON")
	root.AddCommand(newServeCommand(options), newMCPCommand(options), newGCCommand(options), newStopCommand(options))
	root.AddCommand(newTokenCommand(options), newLoginCommand(options), newProjectCommand(options))
	root.AddCommand(
		newCreateCommand(options),
		newPublishCommand(options),
		newListCommand(options),
		newOpenCommand(options),
		newCheckCommand(options),
		newHistoryCommand(options),
		newRollbackCommand(options),
	)
	root.AddCommand(newTasteCommand(options), newSnapshotCommand(options), newExportCommand(options))
	root.AddCommand(newDataCommand(options), newCommentsCommand(options), newTypesCommand(options), newSkillCommand(options))
	root.AddCommand(newDSCommand(options), newShareCommand(options))
	root.AddCommand(&cobra.Command{Use: "version", Short: "Print the version", Args: cobra.NoArgs, Run: func(cmd *cobra.Command, _ []string) {
		fmt.Fprintf(cmd.OutOrStdout(), "studio %s\n", version)
	}})
	return root
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := newRootCommand().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "studio:", err)
		os.Exit(1)
	}
}

func (o *globalOptions) clientConfig() client.Config {
	return client.Config{
		HomeDir:   o.home,
		Addr:      o.addr,
		ServerURL: o.server,
		Token:     o.token,
		TokenFile: o.tokenFile,
	}
}

func withClient(ctx context.Context, options *globalOptions, run func(context.Context, *client.Client) error) error {
	c, err := client.New(options.clientConfig())
	if err != nil {
		return err
	}
	return run(ctx, c)
}
