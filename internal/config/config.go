package config

import (
	"fmt"
	"os"
	"path/filepath"
)

// Config holds the small amount of configuration needed by the tool.
type Config struct {
	DataDir   string
	DBPath    string
	Lang      string
	UserAgent string
}

func Default() (Config, error) {
	dir := os.Getenv("EW_DATA_DIR")
	if dir == "" {
		base := os.Getenv("XDG_DATA_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return Config{}, err
			}
			base = filepath.Join(home, ".local", "share")
		}
		dir = filepath.Join(base, "emergency-wikipedia")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Config{}, fmt.Errorf("create data directory: %w", err)
	}
	db := os.Getenv("EW_DB")
	if db == "" {
		db = filepath.Join(dir, "library.db")
	}
	ua := os.Getenv("EW_USER_AGENT")
	if ua == "" {
		ua = "EmergencyWikipedia/0.1 (offline Wikipedia reader; https://github.com/pbrdmn/emergency-wikipedia)"
	}
	return Config{
		DataDir:   dir,
		DBPath:    db,
		Lang:      "en",
		UserAgent: ua,
	}, nil
}
