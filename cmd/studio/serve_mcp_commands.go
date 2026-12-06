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

	"github.com/agent-studio/studio/internal/daemon"
	mcpservice "github.com/agent-studio/studio/internal/mcp"
	"github.com/spf13/cobra"
)

func newServeCommand(options *globalOptions) *cobra.Command {
	var open bool
	command := &cobra.Command{
		Use: "serve", Short: "Start the local HTTP/WebSocket daemon", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			service, err := daemon.New(daemon.Config{HomeDir: options.home, Addr: options.addr})
			if err != nil {
				return err
			}
			defer service.Close()
			errors := make(chan error, 1)
			go func() { errors <- service.Start(cmd.Context()) }()
			actual, err := waitForListenAddr(cmd.Context(), service, options.addr)
			if err != nil {
				return err
			}
			metadata := map[string]any{
				"addr": actual, "pid": os.Getpid(), "url": service.URL(),
				"version": daemon.Version, "home": service.HomeDir(),
			}
			metadataPath := filepath.Join(service.HomeDir(), "daemon.json")
			if err := writeJSONFile(metadataPath, metadata); err != nil {
				return err
			}
			defer removeDaemonMetadata(metadataPath, os.Getpid())
			fmt.Fprintf(cmd.ErrOrStderr(), "Agent Studio listening on %s\n", service.URL())
			if open {
				if err := openCommandBrowser(service.URL()); err != nil {
					fmt.Fprintln(cmd.ErrOrStderr(), "could not open system browser:", err)
				}
			}
			select {
			case <-cmd.Context().Done():
				return nil
			case err := <-errors:
				return err
			}
		},
	}
	command.Flags().BoolVar(&open, "open", false, "open the workbench in the system browser")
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

func waitForListenAddr(ctx context.Context, service *daemon.Server, configured string) (string, error) {
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		addr := service.Addr()
		if !strings.HasSuffix(configured, ":0") || (addr != "" && !strings.HasSuffix(addr, ":0")) {
			return addr, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", fmt.Errorf("daemon did not bind a listen address")
		case <-ticker.C:
		}
	}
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
	switch runtime.GOOS {
	case "darwin":
		command = exec.Command("open", target)
	case "windows":
		command = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		command = exec.Command("xdg-open", target)
	}
	return command.Run()
}
