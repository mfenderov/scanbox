import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtemp, mkdir, readFile, readdir, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";

import { PDFDocument } from "pdf-lib";

import { PipelineError, savePages } from "../dist/pipeline.js";

const FIXTURE_DIR = fileURLToPath(new URL("./fixtures/pages/", import.meta.url));
const PAGE1 = path.join(FIXTURE_DIR, "page1.jpg");
const PAGE2 = path.join(FIXTURE_DIR, "page2.jpg");
const SAMPLE_PAGES = [PAGE1, PAGE2];

const ROOT = await mkdtemp(path.join(tmpdir(), "scanbox-pipeline-test-"));
after(() => rm(ROOT, { recursive: true, force: true }));

let outDirCounter = 0;

async function makeOutDir() {
  outDirCounter += 1;
  const dir = path.join(ROOT, `out-${outDirCounter}`);
  await mkdir(dir, { recursive: true });
  return dir;
}

function extractText(pdfPath) {
  return execFileSync("pdftotext", [pdfPath, "-"], { encoding: "utf8" }).toLowerCase();
}

async function loadPdf(pdfPath) {
  // pdf-lib rewrites Producer on load unless metadata updates are disabled.
  return PDFDocument.load(await readFile(pdfPath), { updateMetadata: false });
}

function rejectsWith(pattern) {
  return (error) => {
    assert.ok(error instanceof PipelineError, `expected PipelineError, got ${error}`);
    assert.match(error.message, pattern);
    return true;
  };
}

function names(paths) {
  return paths.map((filePath) => path.basename(filePath));
}

test("PDF without OCR combines pages with expected page size and metadata", async () => {
  const outDir = await makeOutDir();
  const created = await savePages(SAMPLE_PAGES, {
    stem: "Scan_2026-12-28_1500",
    folder: outDir,
    ocr: false,
  });

  assert.deepEqual(created, [path.join(outDir, "Scan_2026-12-28_1500.pdf")]);
  assert.ok((await stat(created[0])).size > 0);

  const pdf = await loadPdf(created[0]);
  assert.equal(pdf.getPageCount(), 2);
  assert.equal(pdf.getTitle(), "Scan_2026-12-28_1500");
  assert.equal(pdf.getCreator(), "Scanbox");
  assert.equal(pdf.getProducer(), "Scanbox");
  for (const page of pdf.getPages()) {
    const { width, height } = page.getSize();
    assert.ok(Math.abs(width - (1240 / 300) * 72) < 0.5, `width ${width}`);
    assert.ok(Math.abs(height - (520 / 300) * 72) < 0.5, `height ${height}`);
  }
  assert.deepEqual(await readdir(outDir), ["Scan_2026-12-28_1500.pdf"]);
});

test("PDF with OCR embeds searchable text from both pages", async () => {
  const outDir = await makeOutDir();
  const created = await savePages(SAMPLE_PAGES, {
    stem: "Scan_ocr",
    folder: outDir,
    ocr: true,
    ocrLanguages: "deu+eng",
  });

  assert.equal(created.length, 1);
  const pdf = await loadPdf(created[0]);
  assert.equal(pdf.getPageCount(), 2);

  const text = extractText(created[0]);
  for (const needle of ["scanbox", "invoice", "2026", "erlangen"]) {
    assert.ok(text.includes(needle), `missing ${needle} in: ${text}`);
  }
  const secondPageText = execFileSync(
    "pdftotext",
    ["-f", "2", "-l", "2", created[0], "-"],
    { encoding: "utf8" },
  ).toLowerCase();
  assert.ok(secondPageText.includes("scanbox"), `missing scanbox in page 2: ${secondPageText}`);
  assert.ok(secondPageText.includes("page 2"), `missing page 2 marker: ${secondPageText}`);
  assert.deepEqual(await readdir(outDir), ["Scan_ocr.pdf"]);
});

test("combine=false writes one PDF per page and collisions get -1 suffix", async () => {
  const outDir = await makeOutDir();
  const options = { stem: "Split", folder: outDir, ocr: false, combine: false };

  const first = await savePages(SAMPLE_PAGES, options);
  assert.deepEqual(names(first), ["Split_001.pdf", "Split_002.pdf"]);
  for (const filePath of first) {
    assert.equal((await loadPdf(filePath)).getPageCount(), 1);
  }

  const second = await savePages(SAMPLE_PAGES, options);
  assert.deepEqual(names(second), ["Split-1_001.pdf", "Split-1_002.pdf"]);
});

test("combine=false with OCR adds text to each page PDF", async () => {
  const outDir = await makeOutDir();
  const created = await savePages(SAMPLE_PAGES, {
    stem: "SplitOcr",
    folder: outDir,
    ocr: true,
    ocrLanguages: "deu+eng",
    combine: false,
  });

  assert.deepEqual(names(created), ["SplitOcr_001.pdf", "SplitOcr_002.pdf"]);
  for (const filePath of created) {
    assert.equal((await loadPdf(filePath)).getPageCount(), 1);
    assert.ok(extractText(filePath).includes("scanbox"), `missing text in ${filePath}`);
  }
});

test("combined PDF collisions reserve -1, -2 and keep original bytes", async () => {
  const outDir = await makeOutDir();
  const options = { stem: "Collide", folder: outDir, ocr: false };

  const first = (await savePages(SAMPLE_PAGES, options))[0];
  const originalBytes = await readFile(first);
  const second = (await savePages(SAMPLE_PAGES, options))[0];
  const third = (await savePages(SAMPLE_PAGES, options))[0];

  assert.deepEqual(names([first, second, third]), [
    "Collide.pdf",
    "Collide-1.pdf",
    "Collide-2.pdf",
  ]);
  assert.deepEqual(await readFile(first), originalBytes);
});

test("overwrite replaces the combined PDF atomically", async () => {
  const outDir = await makeOutDir();
  const options = {
    stem: "Over",
    folder: outDir,
    ocr: false,
    overwrite: true,
    combine: true,
  };

  const first = await savePages([PAGE1], options);
  assert.deepEqual(first, [path.join(outDir, "Over.pdf")]);
  assert.equal((await loadPdf(first[0])).getPageCount(), 1);

  const second = await savePages(SAMPLE_PAGES, options);
  assert.deepEqual(second, [path.join(outDir, "Over.pdf")]);
  assert.equal((await loadPdf(second[0])).getPageCount(), 2);
  assert.deepEqual(await readdir(outDir), ["Over.pdf"]);
});

test("overwrite is rejected unless output is a combined PDF", async () => {
  const outDir = await makeOutDir();

  await assert.rejects(
    savePages(SAMPLE_PAGES, {
      stem: "BadOverwrite",
      folder: outDir,
      ocr: false,
      overwrite: true,
      combine: false,
    }),
    rejectsWith(/overwrite requires combined PDF output/),
  );
  await assert.rejects(
    savePages(SAMPLE_PAGES, {
      stem: "BadOverwrite",
      folder: outDir,
      fmt: "jpg",
      ocr: false,
      overwrite: true,
    }),
    rejectsWith(/overwrite requires combined PDF output/),
  );
  assert.deepEqual(await readdir(outDir), []);
});

test("JPG output copies page bytes and avoids collisions", async () => {
  const outDir = await makeOutDir();
  const options = { stem: "Export", folder: outDir, fmt: "jpg", ocr: true };

  const first = await savePages(SAMPLE_PAGES, options);
  assert.deepEqual(names(first), ["Export_001.jpg", "Export_002.jpg"]);
  assert.deepEqual(await readFile(first[0]), await readFile(PAGE1));
  assert.deepEqual(await readFile(first[1]), await readFile(PAGE2));

  const second = await savePages(SAMPLE_PAGES, options);
  assert.deepEqual(names(second), ["Export-1_001.jpg", "Export-1_002.jpg"]);
});

test("invalid requests throw PipelineError with clear messages", async () => {
  const outDir = await makeOutDir();

  await assert.rejects(
    savePages([], { stem: "Empty", folder: outDir }),
    rejectsWith(/No page images to save/),
  );
  await assert.rejects(
    savePages([path.join(outDir, "missing.jpg")], { stem: "Missing", folder: outDir }),
    rejectsWith(/Page image not found/),
  );
  await assert.rejects(
    savePages(SAMPLE_PAGES, { stem: "NoFolder", folder: path.join(outDir, "nope") }),
    rejectsWith(/Target folder does not exist/),
  );
  await assert.rejects(
    savePages(SAMPLE_PAGES, { stem: "BadFmt", folder: outDir, fmt: "png" }),
    rejectsWith(/Unsupported output format/),
  );
});

test("OCR fails clearly when tesseract is missing and cleans temp files", async () => {
  const outDir = await makeOutDir();
  const tempRoot = await makeOutDir();
  const previousTesseract = process.env.SCANBOX_TESSERACT;
  const previousTmpdir = process.env.TMPDIR;
  process.env.SCANBOX_TESSERACT = "/nonexistent/tesseract";
  process.env.TMPDIR = tempRoot;

  try {
    await assert.rejects(
      savePages([PAGE1], { stem: "NoOcr", folder: outDir, ocr: true }),
      rejectsWith(/tesseract/i),
    );
    assert.deepEqual(await readdir(outDir), []);
    assert.deepEqual(await readdir(tempRoot), []);
  } finally {
    if (previousTesseract === undefined) {
      delete process.env.SCANBOX_TESSERACT;
    } else {
      process.env.SCANBOX_TESSERACT = previousTesseract;
    }
    if (previousTmpdir === undefined) {
      delete process.env.TMPDIR;
    } else {
      process.env.TMPDIR = previousTmpdir;
    }
  }
});
