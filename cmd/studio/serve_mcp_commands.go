package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/artifact-studio/studio/internal/blobstore"
	"github.com/artifact-studio/studio/internal/client"
	"github.com/artifact-studio/studio/internal/daemon"
	"github.com/artifact-studio/studio/internal/mcpproxy"
	"github.com/spf13/cobra"
)

func newServeCommand(options *globalOptions) *cobra.Command {
	var open bool
	var mode, openBrowser, publicURL, contentURL string
	var maxBlobBytes, maxRequestBytes int64
	var idleTimeout time.Duration
	command := &cobra.Command{
		Use: "serve", Short: "Start the HTTP/WebSocket daemon", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			listenAddr := options.addr
			if strings.EqualFold(strings.TrimSpace(mode), daemon.ModeRemote) && !cmd.Flags().Changed("addr") {
				listenAddr = "0.0.0.0:4810"
			}
			resolvedPublicURL := strings.TrimSpace(publicURL)
			if resolvedPublicURL == "" && !cmd.Flags().Changed("public-url") {
				resolvedPublicURL = strings.TrimSpace(os.Getenv("STUDIO_PUBLIC_URL"))
			}
			resolvedContentURL := strings.TrimSpace(contentURL)
			if resolvedContentURL == "" && !cmd.Flags().Changed("content-url") {
				resolvedContentURL = strings.TrimSpace(os.Getenv("STUDIO_CONTENT_URL"))
			}
			service, err := daemon.New(daemon.Config{
				HomeDir:         options.home,
				Addr:            listenAddr,
				Mode:            mode,
				OpenBrowser:     openBrowser,
				PublicURL:       resolvedPublicURL,
				ContentURL:      resolvedContentURL,
				MaxBlobBytes:    maxBlobBytes,
				MaxRequestBytes: maxRequestBytes,
				IdleTimeout:     idleTimeout,
			})
			if err != nil {
				return err
			}
			defer service.Close()
			serveErrors := make(chan error, 1)
			go func() { serveErrors <- service.Start(cmd.Context()) }()
			actual, err := waitForDaemonReady(cmd.Context(), service, listenAddr, serveErrors)
			if err != nil {
				return err
			}
			metadata := map[string]any{
				"url":        service.URL(),
				"contentUrl": service.ContentURL(),
				"addr":       actual,
				"pid":        os.Getpid(),
				"mode":       service.Mode(),
				"version":    daemon.Version,
			}
			metadataPath := filepath.Join(service.HomeDir(), "daemon.json")
			if err := writeJSONFileAtomic(metadataPath, metadata); err != nil {
				return err
			}
			defer removeDaemonMetadata(metadataPath, os.Getpid())
			fmt.Fprintf(cmd.ErrOrStderr(), "Artifact Studio (%s) listening on %s (content: %s)\n", service.Mode(), service.URL(), service.ContentURL())
			if service.Mode() == daemon.ModeRemote {
				fmt.Fprintf(cmd.ErrOrStderr(), "Issue per-agent tokens with: studio token create <name> --role agent\n")
			}
			if open && service.Mode() == daemon.ModeLocal {
				if err := client.OpenSystemBrowser(service.URL()); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "could not open system browser:", err)
				}
			}
			select {
			case <-cmd.Context().Done():
				select {
				case <-serveErrors:
				case <-time.After(5 * time.Second):
				}
				return nil
			case err := <-serveErrors:
				return err
			}
		},
	}
	command.Flags().BoolVar(&open, "open", false, "open the workbench in the system browser")
	command.Flags().StringVar(&mode, "mode", daemon.ModeLocal, "deployment mode: local or remote")
	command.Flags().StringVar(&openBrowser, "open-browser", "", "auto-open browser on agent activity in local mode: auto or never")
	command.Flags().StringVar(&publicURL, "public-url", "", "public workbench/API origin URL (required in remote mode)")
	command.Flags().StringVar(&contentURL, "content-url", "", "isolated content origin URL (required in remote mode)")
	command.Flags().Int64Var(&maxBlobBytes, "max-blob-bytes", blobstore.DefaultMaxSize, "maximum size in bytes of a single uploaded blob")
	command.Flags().Int64Var(&maxRequestBytes, "max-request-bytes", daemon.DefaultMaxRequestBytes, "maximum size in bytes of a JSON API request body")
	command.Flags().DurationVar(&idleTimeout, "idle-timeout", 0, "exit cleanly after this idle duration with no HTTP/WS activity or workbench clients (0 disables)")
	return command
}

func newMCPCommand(options *globalOptions) *cobra.Command {
	var agent string
	var preferEmbedded bool
	command := &cobra.Command{
		Use: "mcp", Short: "Bridge Artifact Studio's Streamable HTTP MCP server over stdio", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			proxy, err := mcpproxy.New(cmd.Context(), mcpproxy.Config{
				Client:         options.clientConfig(),
				Agent:          agent,
				PreferEmbedded: preferEmbedded,
				Stdin:          cmd.InOrStdin(),
				Stdout:         cmd.OutOrStdout(),
				Stderr:         cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}
			defer proxy.Close()
			return proxy.Serve(cmd.Context())
		},
	}
	command.Flags().StringVar(&agent, "agent", "", "agent label to attribute MCP writes to (overrides clientInfo)")
	command.Flags().BoolVar(&preferEmbedded, "prefer-embedded", false, "prefer embedded canvas presentation without opening a system browser")
	return command
}

func waitForDaemonReady(ctx context.Context, service *daemon.Server, configured string, serveErrors <-chan error) (string, error) {
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	select {
	case <-service.Started():
		return service.Addr(), nil
	case err := <-serveErrors:
		if err != nil {
			return "", err
		}
		return "", fmt.Errorf("daemon exited before listening on %s", configured)
	case <-ctx.Done():
		return "", ctx.Err()
	case <-deadline.C:
		return "", fmt.Errorf("daemon did not bind a listen address")
	}
}

func waitForListenAddr(ctx context.Context, service *daemon.Server, configured string) (string, error) {
	return waitForDaemonReady(ctx, service, configured, nil)
}

func writeJSONFileAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".studio-meta-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if !committed {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o644); err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	closed = true
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	committed = true
	return nil
}

func removeDaemonMetadata(path string, pid int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var metadata struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(data, &metadata) == nil && metadata.PID == pid {
		_ = os.Remove(path)
	}
}
