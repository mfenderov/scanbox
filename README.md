# Scanbox

[![CI](https://github.com/mfenderov/scanbox/actions/workflows/ci.yml/badge.svg)](https://github.com/mfenderov/scanbox/actions/workflows/ci.yml)

Local web UI and Go library for network scanners that speak eSCL (AirScan). Scan pages from a browser, combine them into one PDF, add an OCR text layer with Tesseract, and save the result to a folder. No cloud service, no account, no Save button.

- Ships as a single native Go binary. No Node.js, Python, or OCRmyPDF runtime is needed.
- HTML-first UI served with Go `html/template` and HTMX. Templates, CSS, HTMX, icons, manifest, and service worker are embedded in the binary.
- Works well on Windows with WSL: the server talks to the scanner on the LAN, and the Windows browser opens `http://localhost:8765`.
- Installs as a PWA in Edge or Chrome.
- Output: PDF and JPG, with optional OCR through the Tesseract CLI.

## Screenshots

![Scanbox desktop view](docs/screenshots/desktop.png)

![Folder browser dialog](docs/screenshots/folder-dialog.png)

![After the first scan](docs/screenshots/after-scan-1.png)

## Requirements

- A network scanner that supports eSCL (for example many HP DeskJet, Brother, and Canon models).
- For OCR: the `tesseract` CLI (version 5) on `PATH` and Tesseract language packs that match `ocr_languages` (default `deu+eng`).
- Prebuilt binaries need no Go toolchain. Building from source needs Go 1.26 or newer; `go.mod` sets the exact minimum.

Scanbox does not need Python, OCRmyPDF, or a Node.js runtime. PDF assembly and merging use the pure-Go `pdfcpu` library inside the binary. Node.js is needed only for the optional Playwright browser checks in `tools/`.

## Install

### GitHub Releases

Download a native binary archive from [GitHub Releases](https://github.com/mfenderov/scanbox/releases). Release assets:

- `scanbox-0.3.0-linux-amd64.tar.gz`
- `scanbox-0.3.0-linux-arm64.tar.gz`
- `scanbox-0.3.0-darwin-arm64.tar.gz`
- `scanbox-0.3.0-windows-amd64.zip` (experimental)
- `checksums.txt`

Each archive contains the `scanbox` binary (`scanbox.exe` on Windows), `README.md`, and `LICENSE`.

Linux amd64 example:

```sh
curl -L -o scanbox.tar.gz https://github.com/mfenderov/scanbox/releases/download/v0.3.0/scanbox-0.3.0-linux-amd64.tar.gz
tar -xzf scanbox.tar.gz
install -m 755 scanbox ~/.local/bin/scanbox
```

For macOS arm64, use the `darwin-arm64` archive. For Windows, unzip the `windows-amd64` archive and run `scanbox.exe`.

### Go install

If you have Go 1.26 or newer:

```sh
go install github.com/mfenderov/scanbox/cmd/scanbox@latest
```

The binary is installed as `scanbox` in `$(go env GOPATH)/bin` (or `GOBIN`).

### From source

```sh
git clone https://github.com/mfenderov/scanbox.git
cd scanbox
go build -trimpath -ldflags "-s -w" -o scanbox ./cmd/scanbox
./scanbox --config examples/config.json
```

## OCR dependencies

Install Tesseract and the language packs that match `ocr_languages` in your config. For example, `deu+eng` needs German and English packs.

**macOS (Homebrew):**

```sh
brew install tesseract tesseract-lang
```

**Ubuntu / WSL:**

```sh
sudo apt install tesseract-ocr tesseract-ocr-deu
```

Add other `tesseract-ocr-<lang>` packages for other languages. On WSL, rootless Homebrew also works if you do not want `sudo`:

```sh
brew install tesseract tesseract-lang
```

Scanbox calls the native Tesseract CLI.

### Tesseract overrides

- `SCANBOX_TESSERACT`: path or name of the Tesseract binary. Set this if `tesseract` is not on `PATH`.
- `SCANBOX_TESSDATA`: directory with `<lang>.traineddata` files and the Tesseract data config files such as `pdf.ttf`, `configs/`, and `tessconfigs/`. If you do not set it, Scanbox uses the system tessdata directory.

## Quick start

1. Create a config from the example:

   ```sh
   mkdir -p ~/.config/scanbox
   cp examples/config.json ~/.config/scanbox/config.json
   ```

   If you installed a prebuilt binary, create `~/.config/scanbox/config.json` by hand from the [schema](#schema).

2. Edit the file: set your scanner URL, folder shortcuts, and browse roots. See [Configuration](#configuration).

3. Start Scanbox:

   ```sh
   scanbox
   ```

   By default, `scanbox` starts the server in the background detached, prints a clickable OSC 8 URL, opens the app in your default browser (including the Windows browser from WSL through `cmd.exe`), and returns to the prompt. Running `scanbox` again stops the old background instance (using the PID from `/api/instance` and `SIGTERM`), starts a new one, and opens the browser again. If another app owns the port, Scanbox reports `EADDRINUSE`.

   CLI: `scanbox [--config PATH] [--host HOST] [--port PORT] [--version] [--help]`. `--version` prints the version, and `--help` shows all options. Config resolution: `--config PATH` > `SCANBOX_CONFIG` > `~/.config/scanbox/config.json`. A missing config exits with code 2 and points to `examples/config.json`.

   For a foreground server (for example under systemd), set `SCANBOX_FOREGROUND=1`:

   ```sh
   SCANBOX_FOREGROUND=1 scanbox --host 127.0.0.1 --port 8765
   ```

   Background server logs go to `~/.cache/scanbox/scanbox.log`.

4. Open <http://localhost:8765> in your browser. On Windows with WSL, open the page in the Windows browser at the same address.

5. Optional: install Scanbox as an app. In Edge or Chrome, use the install icon in the address bar, or the menu item **Apps → Install this site as an app**.

The first scan saves automatically to the target folder. No Save button is needed.

## Configuration

Scanbox looks for the config in this order:

1. `--config PATH`
2. Environment variable `SCANBOX_CONFIG`
3. `~/.config/scanbox/config.json`

If no config exists, Scanbox exits with code 2 and points to `examples/config.json`.

### Schema

| Key | Type | Default | Meaning |
| --- | --- | --- | --- |
| `scanners` | list of `{label, url}` | first entry | Scanner list. `url` is the eSCL base URL, for example `http://192.168.1.50/eSCL`. The first entry is the default. |
| `scanner_url` | string | unset | Legacy single-scanner fallback, used when `scanners` is missing. |
| `folders` | list of `{label, path}` | first entry | Quick shortcuts in the folder browser. The first entry is the default target folder. |
| `browse_roots` | list of paths | `["/mnt/c"]` | Folders that the folder browser may show. |
| `ocr_languages` | string | `"deu+eng"` | Tesseract language list. Also drives the OCR label in the UI. |
| `default_dpi` | integer | `300` | Preferred resolution. Scanbox picks the closest resolution that the scanner reports. |

### WSL example

```json
{
  "scanners": [
    {"label": "HP DeskJet 2700", "url": "http://192.168.1.50/eSCL"}
  ],
  "folders": [
    {"label": "Scans", "path": "/mnt/c/Users/YourName/Documents/Scans"}
  ],
  "browse_roots": ["/mnt/c"],
  "ocr_languages": "deu+eng",
  "default_dpi": 300
}
```

Under WSL, `/mnt/c` is the Windows `C:` drive. The folder browser shows these paths as Windows paths, for example `/mnt/c/Users/YourName/Documents` becomes `C:\Users\YourName\Documents`.

Wireless scanners get their address from DHCP. Set a DHCP reservation in your router, or update the URL when the address changes. A scanner that is offline does not block the page: Scanbox shows fallback options and a notice.

## Web UI

- **Sticky toolbar** with the printer selector and the **Scan** button.
- **Instant page load**: the shell renders immediately with fallback options and an `hx-get="/options"` load hook. Cached capabilities render synchronously. If the scanner is unreachable, an offline notice appears after a 4-second timeout.
- **Printer selector** at the top. Changing it loads scan options from that printer's eSCL `ScannerCapabilities`.
- **Scan options**: resolution, colour mode, input source (flatbed, and feeder/ADF when reported), document intent and type, and page sizes filtered by the maximum scan area. Capabilities are cached per printer for 5 minutes.
- **Document fields**: name, output format (PDF or JPG), target folder, OCR checkbox, and **Combine into single document** checkbox.
- **Folder browser dialog**: quick shortcuts, breadcrumb, Up button, subdirectory grid, and **Select this folder**. It only shows folders below `browse_roots`.
- **Scan page** scans and saves at once. For PDF, page 1 creates the document. Later scans with the same settings add pages to the same PDF. An unchecked **Combine into single document** saves one file per scan.
- Changing the name, folder, format, scan options, OCR setting, combine option, or printer starts a new document.
- Name collisions get `-1`, `-2`, and so on.
- **Open scanned document** opens the saved file in a browser tab.

Saving is safe. The pipeline writes to a temporary file and replaces the target atomically. If a save or OCR step fails, the previous file stays intact. If the scanner is busy (HTTP 503), Scanbox retries for 15 seconds.

PDF OCR creates a searchable PDF: Scanbox runs Tesseract in `pdf` output mode on each page and merges the pages with `pdfcpu`. Scanbox does not rotate or deskew pages before OCR.

JPG output saves one file per page, named `<name>_001.jpg`, and so on. Combine applies to PDF only.

## Library usage

Scanbox is a Go module. The public packages are `scanner`, `formmodel`, `pipeline`, `config`, and `server`. Use the scanner client and pipeline directly:

```go
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mfenderov/scanbox/config"
	"github.com/mfenderov/scanbox/pipeline"
	"github.com/mfenderov/scanbox/scanner"
	"github.com/mfenderov/scanbox/server"
)

func main() {
	sc := scanner.NewEscLScanner("http://192.168.1.50/eSCL", scanner.Options{})
	caps, err := sc.Capabilities()
	if err != nil {
		panic(err)
	}
	fmt.Println("capabilities:", caps)

	jpeg, err := sc.Scan(scanner.DefaultScanSettings())
	if err != nil {
		panic(err)
	}

	dir, err := os.MkdirTemp("", "scanbox-")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)

	jpgPath := filepath.Join(dir, "page-1.jpg")
	if err := os.WriteFile(jpgPath, jpeg, 0o644); err != nil {
		panic(err)
	}

	saved, err := pipeline.SavePages([]string{jpgPath}, pipeline.OutputOptions{
		Stem:         "MyScan",
		Folder:       "/path/to/scans",
		Fmt:          "pdf",
		OCR:          true,
		OCRLanguages: "deu+eng",
		DPI:          300,
		Combine:      true,
	})
	if err != nil {
		panic(err)
	}
	fmt.Println("saved:", saved)

	cfg, err := config.Load("config.json")
	if err != nil {
		panic(err)
	}
	srv := server.New(cfg, server.Options{})
	fmt.Printf("server: %T\n", srv)
}
```

`config.Load` reads a JSON config file. `server.New(cfg, server.Options{})` creates the HTTP server with the embedded UI and APIs.

## Architecture

| Path | Role |
| --- | --- |
| `cmd/scanbox/` | CLI entry point (`main`). |
| `internal/cli/` | Argument parsing, config resolution, detached background launcher, restart of a running instance, browser opener, version variable. |
| `config/` | JSON config loading and defaults. |
| `scanner/` | eSCL client and `ScannerCapabilities` XML parser. |
| `formmodel/` | Builds scan options from capabilities and validates submitted forms. |
| `pipeline/` | PDF creation and page merge with `pdfcpu`, Tesseract CLI OCR, JPG output, atomic overwrite. |
| `server/` | HTTP server, sessions, routes, `/api/instance`, embedded templates and static assets. |
| `server/templates/` | Go `html/template` files. |
| `server/static/` | HTMX, Pico CSS, custom CSS, PWA manifest, service worker, icons. |
| `tools/` | Playwright and axe-core browser checks (Node.js dev tooling only). |

The UI is a single HTML-first page. HTMX swaps fragments for options, browse results, and scan results. Templates and static files are embedded in the binary with `go:embed`. A small service worker and manifest make the page installable as a PWA. Go tests and fixtures live with their packages in `testdata/` directories.

## Development

```sh
go build ./...
go vet ./...
go test ./...
```

`go test ./...` needs `tesseract` with German and English traineddata, and `pdftotext` from `poppler-utils`. On Ubuntu or WSL:

```sh
sudo apt install tesseract-ocr tesseract-ocr-deu poppler-utils
```

Format with `gofmt`. Release builds inject the version with `-ldflags "-X github.com/mfenderov/scanbox/internal/cli.Version=<version>"`; local builds report the default version in `internal/cli` (0.3.0).

Browser checks use Playwright from `tools/`. Node.js is only for these optional dev checks:

```sh
cd tools
npm install
node ui_check.mjs          # visual check, writes screenshots to tools/screenshots/
node ui_check.mjs --e2e    # real scan flow; needs a scanner; cleans up after itself
REVIEW_LABEL=current node ui_review.mjs  # axe-core + layout/focus/tap review -> tools/review/current/
```

Set `SCANBOX_SCANS_DIR` to the folder the E2E check saves into (default: `/mnt/c/Users/YourName/OneDrive/Pictures/Scans`).

No scanner is needed for `go test ./...` or the default browser check.

See [CONTRIBUTING.md](CONTRIBUTING.md) for development and release steps.

## Limitations

- eSCL only. USB scanners, TWAIN, and SANE drivers are not supported.
- A flatbed scans one page per click. Feeder (ADF) options appear only when the device reports them.
- JPG output saves one image file per page. Combine applies to PDF only.
- OCR uses the native Tesseract CLI. Scanbox does not rotate or deskew pages before OCR.
- PDF/A and PNG output are not available. Scanbox does not append pages to an existing PDF file.
- OCR quality depends on Tesseract and the installed language packs.
- Official binaries target Linux amd64/arm64, macOS arm64, and Windows amd64. The Windows binary was verified natively (detached start/restart, UI, folder browsing, eSCL scan to PDF, `/document`, `EADDRINUSE`); OCR needs Tesseract for Windows on `PATH`, and automatic browser opening was not tested. WSL remains the tested Windows setup for OCR.

## License

MIT. See [LICENSE](LICENSE).
