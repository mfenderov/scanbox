package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadReadsAllConfigFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{
		"scanners": [
			{"label": "Network Scanner", "url": "http://192.168.1.50/eSCL"},
			{"label": "Office", "url": "http://192.168.1.60/eSCL"}
		],
		"scanner_url": "http://fallback/eSCL",
		"folders": [
			{"label": "Scans", "path": "/tmp/scans"},
			{"label": "Documents", "path": "/tmp/docs"}
		],
		"browse_roots": ["/tmp", "/mnt/c"],
		"ocr_languages": "deu+eng+fra",
		"default_dpi": 600
	}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	want := Config{
		Scanners: []Scanner{
			{Label: "Network Scanner", URL: "http://192.168.1.50/eSCL"},
			{Label: "Office", URL: "http://192.168.1.60/eSCL"},
		},
		ScannerURL:   "http://fallback/eSCL",
		Folders:      []Folder{{Label: "Scans", Path: "/tmp/scans"}, {Label: "Documents", Path: "/tmp/docs"}},
		BrowseRoots:  []string{"/tmp", "/mnt/c"},
		OCRLanguages: "deu+eng+fra",
		DefaultDPI:   600,
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Fatalf("Load mismatch:\n got: %+v\nwant: %+v", cfg, want)
	}
}

func TestLoadMissingFileReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error for missing file")
	}
	if !strings.Contains(err.Error(), path) {
		t.Fatalf("expected error to mention path %q, got %v", path, err)
	}
}

func TestLoadInvalidJSONReturnsError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"scanners": [`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
	if !strings.Contains(err.Error(), "parse config") {
		t.Fatalf("expected parse config error, got %v", err)
	}
}

func TestDefaults(t *testing.T) {
	var zero Config
	if got := zero.OCRLanguage(); got != "deu+eng" {
		t.Fatalf("OCRLanguage() = %q, want deu+eng", got)
	}
	if got := zero.DPI(); got != 300 {
		t.Fatalf("DPI() = %d, want 300", got)
	}

	explicit := Config{OCRLanguages: "eng+fra", DefaultDPI: 600}
	if got := explicit.OCRLanguage(); got != "eng+fra" {
		t.Fatalf("OCRLanguage() = %q, want eng+fra", got)
	}
	if got := explicit.DPI(); got != 600 {
		t.Fatalf("DPI() = %d, want 600", got)
	}
}

func TestLoadEmptyObjectUsesDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load returned error: %v", err)
	}
	if cfg.OCRLanguage() != "deu+eng" || cfg.DPI() != 300 {
		t.Fatalf("unexpected defaults: ocr=%q dpi=%d", cfg.OCRLanguage(), cfg.DPI())
	}
	if choices := cfg.ScannerChoices(); choices != nil {
		t.Fatalf("ScannerChoices() = %v, want nil", choices)
	}
}

func TestScannerChoices(t *testing.T) {
	scanners := []Scanner{{Label: "A", URL: "http://a/eSCL"}, {Label: "B", URL: "http://b/eSCL"}}
	cfg := Config{Scanners: scanners, ScannerURL: "http://fallback/eSCL"}
	if got := cfg.ScannerChoices(); !reflect.DeepEqual(got, scanners) {
		t.Fatalf("ScannerChoices() = %+v, want configured scanners", got)
	}

	emptyList := Config{Scanners: []Scanner{}, ScannerURL: "http://fallback/eSCL"}
	wantFallback := []Scanner{{Label: "http://fallback/eSCL", URL: "http://fallback/eSCL"}}
	if got := emptyList.ScannerChoices(); !reflect.DeepEqual(got, wantFallback) {
		t.Fatalf("ScannerChoices() = %+v, want %+v", got, wantFallback)
	}

	noScanners := Config{}
	if got := noScanners.ScannerChoices(); got != nil {
		t.Fatalf("ScannerChoices() = %+v, want nil", got)
	}
}
