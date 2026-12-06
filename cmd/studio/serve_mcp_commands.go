package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/agent-studio/studio/internal/blobstore"
	"github.com/agent-studio/studio/internal/daemon"
	mcpservice "github.com/agent-studio/studio/internal/mcp"
	"github.com/spf13/cobra"
)

func newServeCommand(options *globalOptions) *cobra.Command {
	var open bool
	var mode, publicURL, contentURL string
	var maxBlobBytes, maxRequestBytes int64
	command := &cobra.Command{
		Use: "serve", Short: "Start the HTTP/WebSocket daemon", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			listenAddr := options.addr
			if strings.EqualFold(strings.TrimSpace(mode), daemon.ModeRemote) && !cmd.Flags().Changed("addr") {
				listenAddr = "0.0.0.0:4810"
			}
			service, err := daemon.New(daemon.Config{
				HomeDir:         options.home,
				Addr:            listenAddr,
				Mode:            mode,
				PublicURL:       publicURL,
				ContentURL:      contentURL,
				MaxBlobBytes:    maxBlobBytes,
				MaxRequestBytes: maxRequestBytes,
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
			fmt.Fprintf(cmd.ErrOrStderr(), "Agent Studio (%s) listening on %s (content: %s)\n", service.Mode(), service.URL(), service.ContentURL())
			if service.Mode() == daemon.ModeRemote {
				fmt.Fprintf(cmd.ErrOrStderr(), "Issue per-agent tokens with: studio token create <name> --role agent\n")
			}
			if open && service.Mode() == daemon.ModeLocal {
				if err := openCommandBrowser(service.URL()); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "could not open system browser:", err)
				}
			}
			select {
			case <-cmd.Context().Done():
				return nil
			case err := <-serveErrors:
				return err
			}
		},
	}
	command.Flags().BoolVar(&open, "open", false, "open the workbench in the system browser")
	command.Flags().StringVar(&mode, "mode", daemon.ModeLocal, "deployment mode: local or remote")
	command.Flags().StringVar(&publicURL, "public-url", "", "public workbench/API origin URL (required in remote mode)")
	command.Flags().StringVar(&contentURL, "content-url", "", "isolated content origin URL (required in remote mode)")
	command.Flags().Int64Var(&maxBlobBytes, "max-blob-bytes", blobstore.DefaultMaxSize, "maximum size in bytes of a single uploaded blob")
	command.Flags().Int64Var(&maxRequestBytes, "max-request-bytes", daemon.DefaultMaxRequestBytes, "maximum size in bytes of a JSON API request body")
	return command
}

func newMCPCommand(options *globalOptions) *cobra.Command {
	return &cobra.Command{
		Use: "mcp", Short: "Serve Agent Studio MCP tools over stdio", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			service, err := mcpservice.New(options.mcpConfig())
			if err != nil {
				return err
			}
			defer service.Close()
			return service.ServeStdio(cmd.Context())
		},
	}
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

func openCommandBrowser(target string) error {
	var command *exec.Cmd
	if custom := strings.TrimSpace(os.Getenv("STUDIO_OPENER")); custom != "" {
		command = exec.Command(custom, target)
	} else {
		switch runtime.GOOS {
		case "darwin":
			command = exec.Command("open", target)
		case "windows":
			command = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
		default:
			command = exec.Command("xdg-open", target)
		}
	}
	return command.Run()
}
