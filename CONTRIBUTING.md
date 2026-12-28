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

4. The release workflow runs the build, publishes the package to npm, creates the `scanbox-<version>.tgz` package, and publishes a GitHub Release for the tag with generated notes.
5. npm publishing uses Trusted Publishing (OIDC) with provenance. No npm token is stored in GitHub.

One-time npm setup before the first workflow publish: configure the trusted publisher for `scanbox` on npmjs.com (package settings → Trusted publishing: GitHub Actions, user `mfenderov`, repository `scanbox`, workflow `release.yml`, allow `npm publish`), or from a terminal:

```sh
npm trust github scanbox --file release.yml --repo mfenderov/scanbox --allow-publish -y
```

A new trusted publisher configuration must complete its first successful publish within 2 days.

Manual fallback with 2FA:

```sh
npm publish --access public
```

`npm publish` runs the build through `prepack` and uploads the `scanbox` package.

The tag version must match the version in `package.json`.
