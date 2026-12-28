# Scanbox

[![CI](https://github.com/mfenderov/scanbox/actions/workflows/ci.yml/badge.svg)](https://github.com/mfenderov/scanbox/actions/workflows/ci.yml)

Local web UI and library for network scanners that speak eSCL (AirScan). Scan pages from a browser, combine them into one PDF, add an OCR text layer with Tesseract, and save the result to a folder. No cloud service, no account, no Save button.

- Runs on your own machine as a small Node.js server.
- Works well on Windows with WSL: the server talks to the scanner on the LAN, and the Windows browser opens `http://localhost:8765`.
- Installs as a PWA in Edge or Chrome.
- Output: PDF and JPG, with optional OCR.
- No Python required — Tesseract is the only native dependency for OCR.

## Screenshots

![Scanbox desktop view](docs/screenshots/desktop.png)

![Folder browser dialog](docs/screenshots/folder-dialog.png)

![After the first scan](docs/screenshots/after-scan-1.png)

## Requirements

- Node.js 20 or newer.
- A network scanner that supports eSCL (for example many HP DeskJet, Brother and Canon models).
- For OCR: the native `tesseract` CLI on `PATH` (version 5) and Tesseract language packs that match `ocr_languages` (default `deu+eng`).

Scanbox does not need Python or OCRmyPDF. PDF assembly and merging use `pdf-lib`.

## Install

Download the latest `scanbox-<version>.tgz` from [GitHub Releases](https://github.com/mfenderov/scanbox/releases) and install it globally:

```sh
npm install -g https://github.com/mfenderov/scanbox/releases/download/v0.2.1/scanbox-0.2.1.tgz
```

Or run it from a cloned checkout:

### From source

```sh
git clone https://github.com/mfenderov/scanbox.git
cd scanbox
npm install
npm run build
node bin/scanbox.js --config examples/config.json --host 127.0.0.1 --port 8765
```

### OCR dependencies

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

Install the native Tesseract CLI only. Scanbox calls it with `execFile`.

### Tesseract overrides

- `SCANBOX_TESSERACT`: path or name of the Tesseract binary. Set this if `tesseract` is not on `PATH`.
- `SCANBOX_TESSDATA`: directory with `<lang>.traineddata` files and the Tesseract data config files such as `pdf.ttf`, `configs/`, and `tessconfigs/`. If you do not set it, Scanbox uses `<package root>/tessdata` when that directory exists, and the system tessdata otherwise.

## Quick start

1. Create a config from the example:

   ```sh
   mkdir -p ~/.config/scanbox
   cp examples/config.json ~/.config/scanbox/config.json
   ```

2. Edit the file: set your scanner URL, folder shortcuts, and browse roots. See [Configuration](#configuration).

3. Start the server:

   ```sh
   scanbox --config ~/.config/scanbox/config.json --host 127.0.0.1 --port 8765
   ```

   `node bin/scanbox.js` and the installed `scanbox` command accept the same options. `scanbox --version` prints the version, and `scanbox --help` shows all options.

   With no extra flags, `scanbox` starts the server in the background, prints the clickable URL, opens the app in your default browser (including the Windows browser from WSL), and returns to the prompt. Running `scanbox` again stops the old background instance, starts a new one, and opens the browser again. If the port belongs to another app, it reports `EADDRINUSE`.

   For a foreground server (for example under systemd), set `SCANBOX_FOREGROUND=1`. Background server logs go to `~/.cache/scanbox/scanbox.log`.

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
| `folders` | list of `{label, path}` | first entry | Quick shortcuts in the folder browser. The first entry is the default target folder. |
| `browse_roots` | list of paths | `["/mnt/c"]` | Folders that the folder browser may show. |
| `ocr_languages` | string | `"deu+eng"` | Tesseract language list. Also drives the OCR label in the UI. |
| `default_dpi` | integer | `300` | Preferred resolution. Scanbox picks the closest resolution that the scanner reports. |

The legacy key `scanner_url` still works as a one-entry fallback when `scanners` is missing.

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

- **Printer selector** at the top. Changing it loads scan options from that printer's eSCL `ScannerCapabilities`.
- **Scan options**: resolution, colour mode, input source (flatbed, and feeder when reported), document intent and type, and page sizes filtered by the maximum scan area. Capabilities are cached per printer for 5 minutes.
- **Document fields**: name, output format (PDF or JPG), target folder, OCR checkbox, and **Combine into single document** checkbox.
- **Folder browser dialog**: quick shortcuts, Up button, subdirectory grid, and **Select this folder**. It only shows folders below `browse_roots`.
- **Scan page** scans and saves at once. For PDF, page 1 creates the document. Later scans with the same settings add pages to the same PDF. An unchecked **Combine into single document** saves one file per scan.
- Changing the name, folder, format, scan options, OCR setting, combine option, or printer starts a new document.
- Name collisions get `-1`, `-2`, and so on.
- **Open scanned document** opens the saved file in a browser tab.

Saving is safe. Additional pages update the PDF in place with an atomic replace. If a save or OCR step fails, the previous file stays intact. If the scanner is busy (HTTP 503), Scanbox retries for 15 seconds.

PDF OCR creates a searchable PDF: Scanbox runs Tesseract in `pdf` output mode on each page and merges the pages with `pdf-lib`. Scanbox does not rotate or deskew pages before OCR.

JPG output saves one file per page, named `<name>_001.jpg`, and so on. Combine applies to PDF only.

## Library usage

Scanbox is an ESM package with TypeScript types. Use the scanner client and pipeline directly:

```ts
import { mkdtemp, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { EscLScanner, savePages } from "scanbox";

const scanner = new EscLScanner("http://192.168.1.50/eSCL");
const caps = await scanner.capabilities();

const jpeg = await scanner.scan({
  resolution: 300,
  colorMode: "RGB24",
  intent: "Document",
  inputSource: "Platen",
});

const dir = await mkdtemp(join(tmpdir(), "scanbox-"));
const jpgPath = join(dir, "page-1.jpg");
await writeFile(jpgPath, jpeg);

const saved = await savePages([jpgPath], {
  stem: "MyScan",
  folder: "/path/to/scans",
  fmt: "pdf",
  ocr: true,
  ocrLanguages: "deu+eng",
  dpi: 300,
  combine: true,
});
console.log(saved);
```

Embed the web server in your own script:

```ts
import { createServer, loadConfig } from "scanbox";

const server = createServer(loadConfig("config.json"), {
  host: "127.0.0.1",
  port: 8765,
});
```

`savePages` raises `PipelineError` on failure. `EscLScanner` raises `ScanError` on scanner errors. Form validation raises `FormError`.

Public exports: `VERSION`, `EscLScanner`, `ScanError`, `Capabilities`, `ScanSettings`, `savePages`, `PipelineError`, `OutputOptions`, `buildFormOptions`, `parseScanForm`, `FormError`, `FALLBACK_CAPABILITIES`, `createServer`, `loadConfig`, and the related types.

## Architecture

| Module | Role |
| --- | --- |
| `src/index.ts` | Public package exports. |
| `src/scanner.ts` | eSCL client and `Capabilities` parser. |
| `src/form-model.ts` | Builds form options from capabilities and validates scan forms. |
| `src/pipeline.ts` | PDF and JPG assembly, Tesseract OCR, PDF merge, atomic replace. |
| `src/app.ts` | HTTP server, sessions, page store, templates, browse and document APIs. |
| `src/cli.ts` | Argument parsing, config resolution, server start. |
| `bin/scanbox.js` | Command line entry point. |
| `templates/`, `static/` | Nunjucks templates, HTMX, Pico CSS, custom CSS, PWA manifest, service worker, icons. |

The UI is a single HTML-first page. HTMX swaps fragments for options, browse results, and scan results. A small service worker and manifest make the page installable as a PWA.

## Development

```sh
npm install
npm run build
npm test
```

`npm test` builds the TypeScript sources and runs the Node test runner. Tests need `tesseract` with German and English traineddata, and `pdftotext` from `poppler-utils`. On Ubuntu or WSL:

```sh
sudo apt install tesseract-ocr tesseract-ocr-deu poppler-utils
```

Browser checks use Playwright from `tools/`:

```sh
cd tools
npm install
node ui_check.mjs          # visual check, writes screenshots to tools/screenshots/
node ui_check.mjs --e2e    # real scan flow; needs a scanner; cleans up after itself
REVIEW_LABEL=current node ui_review.mjs  # axe-core + layout/focus/tap review -> tools/review/current/
```

Set `SCANBOX_SCANS_DIR` to the folder the E2E check saves into (default: `/mnt/c/Users/YourName/OneDrive/Pictures/Scans`).

No scanner is needed for the default check or for `npm test`.

See [CONTRIBUTING.md](CONTRIBUTING.md) for development and release steps.

## Limitations

- eSCL only. USB scanners, TWAIN, and SANE drivers are not supported.
- A flatbed scans one page per click. Feeder options appear only when the device reports them.
- JPG output saves one image file per page. Combine applies to PDF only.
- OCR uses the native Tesseract CLI. Scanbox does not rotate or deskew pages before OCR.
- PDF/A and PNG output are not available in the Node version. Scanbox does not append pages to an existing PDF file.
- OCR quality depends on Tesseract and the installed language packs.

## License

MIT. See [LICENSE](LICENSE).
