// Package homedir resolves the default studio home directory.
package homedir

import (
	"os"
	"path/filepath"
)

const (
	// Name is the default home directory name under the user's home.
	Name = ".artifact-studio"
	// LegacyName is the directory used before the Artifact Studio rename.
	LegacyName = ".agent-studio"
)

// Default returns <user home>/.artifact-studio. When that directory does not
// exist yet but a legacy <user home>/.agent-studio does, the legacy directory
// is returned so existing installs keep their database, token and blobs.
// It never consults STUDIO_HOME; callers apply flag and env overrides first.
func Default() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return Name
	}
	return In(home)
}

// In applies the same resolution as Default under an explicit user home.
func In(userHome string) string {
	current := filepath.Join(userHome, Name)
	if isDir(current) {
		return current
	}
	legacy := filepath.Join(userHome, LegacyName)
	if isDir(legacy) {
		return legacy
	}
	return current
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
