import { execFile, type ExecFileException } from "node:child_process";
import { randomBytes } from "node:crypto";
import { constants, existsSync } from "node:fs";
import {
  access,
  copyFile,
  mkdtemp,
  readFile,
  rename,
  rm,
  stat,
  writeFile,
} from "node:fs/promises";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { PDFDocument } from "pdf-lib";

export type OutputFormat = "pdf" | "jpg";

export class PipelineError extends Error {
  constructor(message: string, options?: ErrorOptions) {
    super(message, options);
    this.name = "PipelineError";
  }
}

export interface OutputOptions {
  stem: string;
  folder: string;
  fmt?: OutputFormat; // default "pdf"
  ocr?: boolean; // default true
  ocrLanguages?: string; // default "deu+eng"
  dpi?: number; // default 300
  combine?: boolean; // default true
  overwrite?: boolean; // default false; only allowed for fmt pdf + combine true
}

interface ResolvedOptions {
  stem: string;
  folder: string;
  fmt: OutputFormat;
  ocr: boolean;
  ocrLanguages: string;
  dpi: number;
  combine: boolean;
  overwrite: boolean;
}

const SUPPORTED_FORMATS: ReadonlySet<string> = new Set(["pdf", "jpg"]);
const DEFAULT_OCR_LANGUAGES = "deu+eng";
const DEFAULT_DPI = 300;
const OCR_TIMEOUT_MS = 300_000;
const EXEC_DETAIL_LIMIT = 2000;
const PACKAGE_ROOT = path.resolve(
  path.dirname(fileURLToPath(import.meta.url)),
  "..",
);

function resolveOptions(options: OutputOptions): ResolvedOptions {
  return {
    stem: options.stem,
    folder: options.folder,
    fmt: options.fmt ?? "pdf",
    ocr: options.ocr ?? true,
    ocrLanguages: options.ocrLanguages ?? DEFAULT_OCR_LANGUAGES,
    dpi: options.dpi ?? DEFAULT_DPI,
    combine: options.combine ?? true,
    overwrite: options.overwrite ?? false,
  };
}

async function validateRequest(
  pageImages: string[],
  options: ResolvedOptions,
): Promise<void> {
  if (!SUPPORTED_FORMATS.has(options.fmt)) {
    throw new PipelineError(`Unsupported output format: ${options.fmt}`);
  }
  if (pageImages.length === 0) {
    throw new PipelineError("No page images to save");
  }
  if (options.overwrite && (options.fmt !== "pdf" || !options.combine)) {
    throw new PipelineError("overwrite requires combined PDF output");
  }
  if (!Number.isFinite(options.dpi) || options.dpi <= 0) {
    throw new PipelineError("dpi must be a positive number");
  }
  if (!(await isDirectory(options.folder))) {
    throw new PipelineError(`Target folder does not exist: ${options.folder}`);
  }
  for (const pageImage of pageImages) {
    if (!(await isFile(pageImage))) {
      throw new PipelineError(`Page image not found: ${pageImage}`);
    }
  }
}

async function isDirectory(target: string): Promise<boolean> {
  try {
    return (await stat(target)).isDirectory();
  } catch {
    return false;
  }
}

async function isFile(target: string): Promise<boolean> {
  try {
    return (await stat(target)).isFile();
  } catch {
    return false;
  }
}

async function fileExists(target: string): Promise<boolean> {
  try {
    await access(target);
    return true;
  } catch {
    return false;
  }
}

export async function savePages(
  pageImages: string[],
  options: OutputOptions,
): Promise<string[]> {
  const resolved = resolveOptions(options);
  await validateRequest(pageImages, resolved);
  if (resolved.fmt === "jpg") {
    return saveJpgPages(pageImages, resolved);
  }
  if (!resolved.combine) {
    return savePdfsPerPage(pageImages, resolved);
  }
  return saveCombinedPdf(pageImages, resolved);
}

async function saveCombinedPdf(
  pageImages: string[],
  options: ResolvedOptions,
): Promise<string[]> {
  const stem = options.overwrite
    ? options.stem
    : await reserveStem(options.stem, (candidate) =>
        fileExists(combinedPdfPath(options.folder, candidate)),
      );
  const destination = combinedPdfPath(options.folder, stem);
  const bytes = options.ocr
    ? await withWorkDir((workDir) =>
        buildOcrPdf(pageImages, options, workDir, stem),
      )
    : await assembleImagePdf(pageImages, options.dpi, stem);
  if (options.overwrite) {
    await replaceFileAtomically(destination, bytes);
  } else {
    await writeNewFile(destination, bytes);
  }
  return [destination];
}

async function savePdfsPerPage(
  pageImages: string[],
  options: ResolvedOptions,
): Promise<string[]> {
  const stem = await reserveStem(options.stem, (candidate) =>
    anyPageFileExists(options.folder, candidate, pageImages.length, "pdf"),
  );
  const createPages = async (
    buildPage: (pageImage: string) => Promise<Buffer>,
  ): Promise<string[]> => {
    const created: string[] = [];
    for (const [index, pageImage] of pageImages.entries()) {
      const bytes = await buildPage(pageImage);
      const destination = pageOutputPath(
        options.folder,
        stem,
        index + 1,
        "pdf",
      );
      await writeNewFile(destination, bytes);
      created.push(destination);
    }
    return created;
  };
  if (!options.ocr) {
    return createPages((pageImage) =>
      assembleImagePdf([pageImage], options.dpi, stem),
    );
  }
  return withWorkDir((workDir) =>
    createPages((pageImage) =>
      buildOcrPdf([pageImage], options, workDir, stem),
    ),
  );
}

async function saveJpgPages(
  pageImages: string[],
  options: ResolvedOptions,
): Promise<string[]> {
  const stem = await reserveStem(options.stem, (candidate) =>
    anyPageFileExists(options.folder, candidate, pageImages.length, "jpg"),
  );
  const created: string[] = [];
  for (const [index, pageImage] of pageImages.entries()) {
    const destination = pageOutputPath(options.folder, stem, index + 1, "jpg");
    await copyNewFile(pageImage, destination);
    created.push(destination);
  }
  return created;
}

function combinedPdfPath(folder: string, stem: string): string {
  return path.join(folder, `${stem}.pdf`);
}

function pageOutputPath(
  folder: string,
  stem: string,
  pageNumber: number,
  extension: string,
): string {
  const number = String(pageNumber).padStart(3, "0");
  return path.join(folder, `${stem}_${number}.${extension}`);
}

async function anyPageFileExists(
  folder: string,
  stem: string,
  pageCount: number,
  extension: string,
): Promise<boolean> {
  const candidates: string[] = [];
  for (let number = 1; number <= pageCount; number += 1) {
    candidates.push(pageOutputPath(folder, stem, number, extension));
  }
  const existing = await Promise.all(candidates.map((candidate) => fileExists(candidate)));
  return existing.some(Boolean);
}

async function reserveStem(
  stem: string,
  isTaken: (candidate: string) => Promise<boolean>,
): Promise<string> {
  let counter = 0;
  for (;;) {
    const candidate = counter === 0 ? stem : `${stem}-${counter}`;
    if (!(await isTaken(candidate))) {
      return candidate;
    }
    counter += 1;
  }
}

async function withWorkDir<T>(
  action: (workDir: string) => Promise<T>,
): Promise<T> {
  const workDir = await createWorkDir();
  try {
    return await action(workDir);
  } finally {
    await rm(workDir, { recursive: true, force: true });
  }
}

async function createWorkDir(): Promise<string> {
  try {
    return await mkdtemp(path.join(tmpdir(), "scanbox-"));
  } catch (error) {
    throw new PipelineError(
      `Could not create temporary directory: ${errorMessage(error)}`,
      { cause: error },
    );
  }
}

async function buildOcrPdf(
  pageImages: string[],
  options: ResolvedOptions,
  workDir: string,
  title: string,
): Promise<Buffer> {
  const pagePdfs: string[] = [];
  for (const pageImage of pageImages) {
    const outBase = path.join(workDir, `ocr-${randomBytes(6).toString("hex")}`);
    pagePdfs.push(await ocrPage(pageImage, outBase, options));
  }
  return mergePdfs(pagePdfs, title);
}

function applyMetadata(document: PDFDocument, title: string): void {
  document.setCreator("Scanbox");
  document.setProducer("Scanbox");
  document.setTitle(title);
}

async function assembleImagePdf(
  pageImages: string[],
  dpi: number,
  title: string,
): Promise<Buffer> {
  try {
    const document = await PDFDocument.create();
    for (const pageImage of pageImages) {
      const image = await document.embedJpg(await readFile(pageImage));
      const width = (image.width / dpi) * 72;
      const height = (image.height / dpi) * 72;
      const page = document.addPage([width, height]);
      page.drawImage(image, { x: 0, y: 0, width, height });
    }
    applyMetadata(document, title);
    return Buffer.from(await document.save());
  } catch (error) {
    throw new PipelineError(
      `Could not assemble PDF from pages: ${errorMessage(error)}`,
      { cause: error },
    );
  }
}

async function mergePdfs(pagePdfs: string[], title: string): Promise<Buffer> {
  try {
    const merged = await PDFDocument.create();
    for (const pdfPath of pagePdfs) {
      const source = await PDFDocument.load(await readFile(pdfPath));
      const copied = await merged.copyPages(source, source.getPageIndices());
      for (const page of copied) {
        merged.addPage(page);
      }
    }
    applyMetadata(merged, title);
    return Buffer.from(await merged.save());
  } catch (error) {
    throw new PipelineError(
      `Could not assemble PDF from pages: ${errorMessage(error)}`,
      { cause: error },
    );
  }
}

async function ocrPage(
  pageImage: string,
  outBase: string,
  options: ResolvedOptions,
): Promise<string> {
  const executable = process.env.SCANBOX_TESSERACT || "tesseract";
  const args = [
    pageImage,
    outBase,
    "-l",
    options.ocrLanguages,
    "--dpi",
    String(options.dpi),
  ];
  const tessdata = tessdataDir();
  if (tessdata) {
    args.push("--tessdata-dir", tessdata);
  }
  args.push("pdf");
  await runTesseract(executable, args);
  return `${outBase}.pdf`;
}

function tessdataDir(): string | undefined {
  const override = process.env.SCANBOX_TESSDATA;
  if (override) {
    return override;
  }
  const bundled = path.join(PACKAGE_ROOT, "tessdata");
  return existsSync(bundled) ? bundled : undefined;
}

function runTesseract(executable: string, args: string[]): Promise<void> {
  return new Promise((resolve, reject) => {
    execFile(
      executable,
      args,
      { timeout: OCR_TIMEOUT_MS, maxBuffer: 16 * 1024 * 1024, encoding: "utf8" },
      (error: ExecFileException | null, stdout: string, stderr: string) => {
        if (!error) {
          resolve();
          return;
        }
        reject(tesseractError(error, stdout, stderr));
      },
    );
  });
}

function tesseractError(
  error: ExecFileException,
  stdout: string,
  stderr: string,
): PipelineError {
  if (error.code === "ENOENT") {
    return new PipelineError("tesseract is not installed or not on PATH", {
      cause: error,
    });
  }
  if (error.killed || error.code === "ETIMEDOUT") {
    return new PipelineError(
      `tesseract timed out after ${OCR_TIMEOUT_MS / 1000} seconds`,
      { cause: error },
    );
  }
  if (typeof error.code === "string") {
    return new PipelineError(`tesseract failed to start: ${error.message}`, {
      cause: error,
    });
  }
  const detail = execDetail(stderr, stdout);
  const suffix = detail ? `: ${detail}` : "";
  return new PipelineError(
    `tesseract failed with exit code ${error.code ?? "unknown"}${suffix}`,
    { cause: error },
  );
}

function execDetail(stderr: string, stdout: string): string {
  const text = stderr.trim() || stdout.trim();
  return text.length > EXEC_DETAIL_LIMIT
    ? text.slice(-EXEC_DETAIL_LIMIT)
    : text;
}

async function writeNewFile(
  destination: string,
  bytes: Uint8Array,
): Promise<void> {
  try {
    await writeFile(destination, bytes, { flag: "wx" });
  } catch (error) {
    throw new PipelineError(
      `Could not write ${destination}: ${errorMessage(error)}`,
      { cause: error },
    );
  }
}

async function replaceFileAtomically(
  destination: string,
  bytes: Uint8Array,
): Promise<void> {
  const tempPath = path.join(
    path.dirname(destination),
    `.scanbox-${randomBytes(8).toString("hex")}.tmp`,
  );
  try {
    await writeFile(tempPath, bytes, { flag: "wx" });
    await rename(tempPath, destination);
  } catch (error) {
    await rm(tempPath, { force: true }).catch(() => undefined);
    throw new PipelineError(
      `Could not write ${destination}: ${errorMessage(error)}`,
      { cause: error },
    );
  }
}

async function copyNewFile(
  source: string,
  destination: string,
): Promise<void> {
  try {
    await copyFile(source, destination, constants.COPYFILE_EXCL);
  } catch (error) {
    throw new PipelineError(
      `Could not write ${destination}: ${errorMessage(error)}`,
      { cause: error },
    );
  }
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}
