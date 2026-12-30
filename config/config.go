// Package config loads Scanbox configuration from JSON files.
package config

import (
	"encoding/json"
	"fmt"
	"os"
)

// Scanner is a configured scanner entry.
type Scanner struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// Folder is a configured target folder shortcut.
type Folder struct {
	Label string `json:"label"`
	Path  string `json:"path"`
}

// Config is the Scanbox configuration file shape.
type Config struct {
	Scanners     []Scanner `json:"scanners"`
	ScannerURL   string    `json:"scanner_url"`
	Folders      []Folder  `json:"folders"`
	BrowseRoots  []string  `json:"browse_roots"`
	OCRLanguages string    `json:"ocr_languages"`
	DefaultDPI   int       `json:"default_dpi"`
}

// Load reads and decodes the JSON configuration at path.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, nil
}

// ScannerChoices returns configured scanners, falling back to ScannerURL.
func (c Config) ScannerChoices() []Scanner {
	if len(c.Scanners) > 0 {
		return c.Scanners
	}
	if c.ScannerURL != "" {
		return []Scanner{{Label: c.ScannerURL, URL: c.ScannerURL}}
	}
	return nil
}

// OCRLanguage returns the configured OCR languages or the default.
func (c Config) OCRLanguage() string {
	if c.OCRLanguages != "" {
		return c.OCRLanguages
	}
	return "deu+eng"
}

// DPI returns the configured preferred DPI or the default.
func (c Config) DPI() int {
	if c.DefaultDPI > 0 {
		return c.DefaultDPI
	}
	return 300
}
