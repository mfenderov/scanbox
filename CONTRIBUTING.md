# Contributing

Thanks for your interest in Scanbox.

## Setup

```sh
npm install
npm run build
```

Scanbox requires Node.js 20 or newer.

## Tests

Run the full test suite before you open a pull request:

```sh
npm test
```

`npm test` builds the TypeScript sources and runs the Node test runner. The tests need the native `tesseract` CLI with German and English language packs, and `pdftotext` from `poppler-utils`.

On Ubuntu or WSL:

```sh
sudo apt install tesseract-ocr tesseract-ocr-deu poppler-utils
```

On macOS:

```sh
brew install tesseract tesseract-lang poppler
```

## Browser checks

For UI changes, run the browser checks:

```sh
cd tools
npm install
node ui_check.mjs
node ui_check.mjs --e2e
```

The default check writes screenshots to `tools/screenshots/`. The `--e2e` check needs a real scanner and cleans up after itself.

## Guidelines

- Use TypeScript strict mode. Keep the UI HTML-first with Nunjucks templates and HTMX fragments.
- Do not add a frontend build step.
- Do not add Python or OCRmyPDF. Tesseract is the only native dependency for OCR.
- Write tests for scanner, pipeline, and form model changes.
- Follow the existing code style.

## Release

Maintainers release from a clean `main` branch after `npm test` passes.

1. Update the version in `package.json`.
2. Commit the version change.
3. Create and push a tag such as `v0.1.0`:

   ```sh
   git tag v0.1.0
   git push origin v0.1.0
   ```

4. The release workflow runs the build, creates the `scanbox-<version>.tgz` package, and publishes a GitHub Release for the tag with generated notes. The tarball is the install artifact (`npm install -g <tarball URL>`).

npm registry publishing is not automated: npm requires maintainer 2FA approval (staged publishing and trusted publisher setup). GitHub Releases is the official distribution channel.

The tag version must match the version in `package.json`.
