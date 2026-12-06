package auth

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveClientToken resolves a client bearer token using the §4.1 priority:
//
//	--token > STUDIO_TOKEN > --token-file > <home>/token
//
// If --token-file is explicitly provided and cannot be read or is empty, an
// error is returned immediately without falling back to <home>/token.
func ResolveClientToken(flagToken, flagTokenFile, homeDir string) (string, error) {
	if token := strings.TrimSpace(flagToken); token != "" {
		return token, nil
	}
	if token := strings.TrimSpace(os.Getenv("STUDIO_TOKEN")); token != "" {
		return token, nil
	}
	if file := strings.TrimSpace(flagTokenFile); file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read token file %q: %w", file, err)
		}
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("token file %q is empty", file)
		}
		return token, nil
	}
	if home := strings.TrimSpace(homeDir); home != "" {
		tokenPath := filepath.Join(home, "token")
		data, err := os.ReadFile(tokenPath)
		if err != nil {
			return "", err
		}
		token := strings.TrimSpace(string(data))
		if token == "" {
			return "", fmt.Errorf("token file %q is empty", tokenPath)
		}
		return token, nil
	}
	return "", os.ErrNotExist
}
