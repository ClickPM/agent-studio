package exporters

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

func (m *Manager) exportPage(ctx context.Context, req ExportRequest, outputPath string) error {
	switch req.Format {
	case "html":
		source := firstExisting(
			filepath.Join(req.RootDir, "index.html"),
			filepath.Join(req.RootDir, "project", "index.html"),
		)
		if source == "" {
			return fmt.Errorf("export: page index.html not found")
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		standalone, err := inlineStandaloneHTML(req.RootDir, filepath.Dir(source), data)
		if err != nil {
			return fmt.Errorf("export: inline page assets: %w", err)
		}
		return writeAtomic(outputPath, standalone, 0o644)
	case "png", "pdf":
		return m.exportBrowser(ctx, req, outputPath)
	case "zip":
		return zipDirectoryIncludingManifest(ctx, req.RootDir, outputPath)
	default:
		return fmt.Errorf("export: page does not support format %q", req.Format)
	}
}
