package main

import (
	"context"
	"fmt"

	"github.com/artifact-studio/studio/internal/client"
	"github.com/spf13/cobra"
)

type gcSummary struct {
	PurgedArtifacts int
	DeletedBlobs    int
	FreedBytes      int64
}

func gcSummaryFromResult(value any) (gcSummary, error) {
	var out gcSummary
	if err := decodeResultField(value, "purgedArtifacts", "gc result", &out.PurgedArtifacts); err != nil {
		return gcSummary{}, err
	}
	if err := decodeResultField(value, "deletedBlobs", "gc result", &out.DeletedBlobs); err != nil {
		return gcSummary{}, err
	}
	if err := decodeResultField(value, "freedBytes", "gc result", &out.FreedBytes); err != nil {
		return gcSummary{}, err
	}
	return out, nil
}

func newGCCommand(options *globalOptions) *cobra.Command {
	var purgeAfter, blobGrace string
	command := &cobra.Command{
		Use:   "gc",
		Short: "Purge old soft-deleted artifacts and unreferenced blobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.GC(ctx, purgeAfter, blobGrace)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				summary, err := gcSummaryFromResult(result)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "purged %d artifact(s), deleted %d blob(s), freed %d bytes\n",
					summary.PurgedArtifacts, summary.DeletedBlobs, summary.FreedBytes)
				return nil
			})
		},
	}
	command.Flags().StringVar(&purgeAfter, "purge-after", "30d", "hard-delete artifacts soft-deleted longer than this duration")
	command.Flags().StringVar(&blobGrace, "blob-grace", "24h", "delete unreferenced blobs older than this duration")
	return command
}

func newStopCommand(options *globalOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "stop",
		Short: "Gracefully stop the running Artifact Studio daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withClient(cmd.Context(), options, func(ctx context.Context, c *client.Client) error {
				result, err := c.Stop(ctx)
				if err != nil {
					return err
				}
				if options.json {
					return writeCommandJSON(cmd, result)
				}
				running, _ := result["running"].(bool)
				if !running {
					fmt.Fprintln(cmd.OutOrStdout(), "daemon is not running")
					return nil
				}
				fmt.Fprintln(cmd.OutOrStdout(), "daemon stopped")
				return nil
			})
		},
	}
	return command
}
