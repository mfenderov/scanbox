# Contributing

Thanks for your interest in Scanbox.

## Setup

Scanbox requires Go 1.26 or newer. Check the `go` directive in `go.mod` for the exact minimum.

Tests need the native `tesseract` CLI with German and English language packs, and `pdftotext` from `poppler-utils`:

```sh
sudo apt install tesseract-ocr tesseract-ocr-deu poppler-utils
```

On macOS:

```sh
brew install tesseract tesseract-lang poppler
```

Build the binary:

```sh
go build -trimpath -ldflags "-s -w" -o scanbox ./cmd/scanbox
./scanbox --config examples/config.json
```

## Tests

Run the full test suite before you open a pull request:

```sh
go test ./...
```

Also run the formatter and vet:

```sh
gofmt -l .
go vet ./...
```

Tests cover the scanner client, capability parsing, form model, pipeline, config loading, server routes, and CLI. Test fixtures live in the `testdata/` directories of the packages. No scanner is needed for `go test ./...`.

## Browser checks

For UI changes, run the browser checks from `tools/`. Node.js is only for these optional dev tools:

```sh
cd tools
npm install
node ui_check.mjs
node ui_check.mjs --e2e
REVIEW_LABEL=current node ui_review.mjs
```

The default check writes screenshots to `tools/screenshots/`. The `--e2e` check needs a real scanner and cleans up after itself. The review script runs axe-core plus layout, focus, and tap checks and writes to `tools/review/current/`.

## Guidelines

- Use the Go standard library and keep the UI HTML-first with `html/template` and HTMX.
- Do not add a frontend build step.
- Do not add Python, OCRmyPDF, or a Node.js runtime dependency. Tesseract is the only native dependency for OCR. Node.js is only for the optional browser checks in `tools/`.
- Keep templates and static assets embedded in `server/` so the binary stays self-contained.
- Use `pdfcpu` for PDF creation and merging.
- Write tests for scanner, form model, pipeline, and server changes.
- Keep the UI and CLI behavior stable. Run `gofmt`, `go vet ./...`, and `go test ./...` before you open a pull request.

## Release

Maintainers release from a clean `main` branch after `go test ./...` passes.

1. Update the default version in `internal/cli` and the versioned install URLs in docs if needed.
2. Commit the version change.
3. Create and push a tag such as `v0.3.0`:

   ```sh
   git tag v0.3.0
   git push origin v0.3.0
   ```

4. The release workflow builds native binaries for Linux amd64/arm64, macOS arm64, and Windows amd64. It injects the tag version with `-ldflags "-X github.com/mfenderov/scanbox/internal/cli.Version=<version>"`, creates the four platform archives plus `checksums.txt`, and publishes a GitHub Release with generated notes.

GitHub Releases is the official distribution channel. Users can also install from source with `go install github.com/mfenderov/scanbox/cmd/scanbox@latest`; keep the source default version in sync with the release tag.
