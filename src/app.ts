import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

import nunjucks from "nunjucks";

import {
  FALLBACK_CAPABILITIES,
  FormError,
  buildFormOptions,
  parseScanForm,
} from "./form-model.js";
import type { FormOptions, ScanRequest } from "./form-model.js";
import { PipelineError, savePages } from "./pipeline.js";
import type { OutputOptions } from "./pipeline.js";
import { EscLScanner } from "./scanner.js";
import type { Capabilities, ScanSettings } from "./scanner.js";

export interface ScannerConfig {
  label: string;
  url: string;
}

export interface FolderConfig {
  label: string;
  path: string;
}

export interface AppConfig {
  scanners?: ScannerConfig[];
  scanner_url?: string;
  folders?: FolderConfig[];
  browse_roots?: string[];
  ocr_languages?: string;
  default_dpi?: number;
  [key: string]: unknown;
}

export interface ScannerLike {
  capabilities(): Promise<Capabilities>;
  scan(settings?: ScanSettings): Promise<Buffer>;
}

export interface ServerOptions {
  scannerFactory?: (url: string) => ScannerLike;
  savePagesFn?: typeof savePages;
  sessionRoot?: string;
  capabilityTtlMs?: number;
}

interface SessionState {
  pages: string[];
  counter: number;
  jobKey: string | null;
  output: string | null;
}

type SendFn = (
  status: number,
  body: string | Buffer,
  contentType: string,
  headers?: Record<string, string>,
) => void;

const MODULE_DIR = path.dirname(fileURLToPath(import.meta.url));
const PACKAGE_ROOT = path.resolve(MODULE_DIR, "..");
const TEMPLATES_DIR = path.resolve(PACKAGE_ROOT, "templates");
const STATIC_DIR = path.resolve(PACKAGE_ROOT, "static");

const STATIC_TYPES: Record<string, string> = {
  ".css": "text/css; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".png": "image/png",
  ".svg": "image/svg+xml",
  ".webmanifest": "application/manifest+json; charset=utf-8",
};
const DOCUMENT_TYPES: Record<string, string> = {
  ".pdf": "application/pdf",
  ".jpg": "image/jpeg",
  ".jpeg": "image/jpeg",
  ".png": "image/png",
};

const env = nunjucks.configure(TEMPLATES_DIR, { autoescape: true });
env.addFilter("urlencode", (value: string) => encodeURIComponent(String(value ?? "")));

export function loadConfig(filePath: string): AppConfig {
  return JSON.parse(fs.readFileSync(filePath, "utf8")) as AppConfig;
}

function render(template: string, context: Record<string, unknown>): string {
  return env.render(template, context);
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function realPathOrNull(value: string): string | null {
  try {
    return fs.realpathSync(value);
  } catch {
    return null;
  }
}

function isDirectory(candidate: string): boolean {
  try {
    return fs.statSync(candidate).isDirectory();
  } catch {
    return false;
  }
}

function isWithin(candidate: string, root: string): boolean {
  const relative = path.relative(root, candidate);
  return relative === "" || (!relative.startsWith("..") && !path.isAbsolute(relative));
}

function displayPath(value: string): string {
  if (value === "/mnt/c") {
    return "C:\\";
  }
  if (value.startsWith("/mnt/c/")) {
    return "C:\\" + value.slice("/mnt/c/".length).split("/").join("\\");
  }
  return value;
}

function defaultName(): string {
  const now = new Date();
  const pad = (value: number): string => String(value).padStart(2, "0");
  return `Scan_${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}_${pad(now.getHours())}${pad(now.getMinutes())}`;
}

function readCookie(req: http.IncomingMessage, name: string): string | undefined {
  const header = req.headers.cookie ?? "";
  for (const part of header.split(";")) {
    const separator = part.indexOf("=");
    if (separator < 0) {
      continue;
    }
    if (part.slice(0, separator).trim() === name) {
      return decodeURIComponent(part.slice(separator + 1).trim());
    }
  }
  return undefined;
}

function readBody(req: http.IncomingMessage): Promise<string> {
  return new Promise((resolve, reject) => {
    const chunks: Buffer[] = [];
    let size = 0;
    req.on("data", (chunk: Buffer) => {
      size += chunk.length;
      if (size > 1_000_000) {
        reject(new Error("Request body too large"));
        req.destroy();
        return;
      }
      chunks.push(chunk);
    });
    req.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")));
    req.on("error", reject);
  });
}

function parseFormBody(body: string): Record<string, string> {
  const params = new URLSearchParams(body);
  const form: Record<string, string> = {};
  for (const [key, value] of params) {
    if (!(key in form)) {
      form[key] = value;
    }
  }
  return form;
}

function removeFile(filePath: string): void {
  try {
    fs.unlinkSync(filePath);
  } catch {
    // Ignore missing files.
  }
}

export function createServer(config: AppConfig, options: ServerOptions = {}): http.Server {
  const scannerFactory =
    options.scannerFactory ?? ((url: string): ScannerLike => new EscLScanner(url));
  const savePagesFn = options.savePagesFn ?? savePages;
  const sessionRoot =
    options.sessionRoot ??
    path.join(
      process.env.XDG_CACHE_HOME ?? path.join(os.homedir(), ".cache"),
      "scanbox",
      "sessions",
    );
  const capabilityTtlMs = options.capabilityTtlMs ?? 300_000;

  const sessions = new Map<string, SessionState>();
  const capabilityCache = new Map<
    string,
    { expires: number; capabilities: Capabilities }
  >();

  const scannerChoices = (): ScannerConfig[] => {
    if (config.scanners && config.scanners.length > 0) {
      return config.scanners.map((scanner) => ({
        label: scanner.label,
        url: scanner.url,
      }));
    }
    if (config.scanner_url) {
      return [{ label: config.scanner_url, url: config.scanner_url }];
    }
    return [];
  };

  const browseRoots = (): string[] => {
    const raw =
      config.browse_roots && config.browse_roots.length > 0
        ? config.browse_roots
        : [os.homedir()];
    return raw.map((root) => realPathOrNull(root) ?? path.resolve(root));
  };

  const isBrowseable = (candidate: string): boolean => {
    const real = realPathOrNull(candidate);
    if (!real || !isDirectory(real)) {
      return false;
    }
    return browseRoots().some((root) => isWithin(real, root));
  };

  const isValidTarget = (folder: string): boolean => {
    if (!isBrowseable(folder)) {
      return false;
    }
    const real = realPathOrNull(folder);
    if (!real) {
      return false;
    }
    try {
      fs.accessSync(real, fs.constants.W_OK);
      return true;
    } catch {
      return false;
    }
  };

  async function capabilitiesFor(scannerUrl: string): Promise<Capabilities> {
    const cached = capabilityCache.get(scannerUrl);
    if (cached && cached.expires > Date.now()) {
      return cached.capabilities;
    }
    const capabilities = await scannerFactory(scannerUrl).capabilities();
    capabilityCache.set(scannerUrl, {
      expires: Date.now() + capabilityTtlMs,
      capabilities,
    });
    return capabilities;
  }

  async function optionsFor(scannerUrl: string): Promise<FormOptions> {
    try {
      const capabilities = await capabilitiesFor(scannerUrl);
      return buildFormOptions(capabilities, config, { notice: null });
    } catch (error) {
      return buildFormOptions(FALLBACK_CAPABILITIES, config, {
        notice: `Could not read printer capabilities: ${errorMessage(error)}`,
      });
    }
  }

  function browseStart(requested: string): string {
    if (requested && isBrowseable(requested)) {
      return realPathOrNull(requested) ?? path.resolve(requested);
    }
    for (const folder of config.folders ?? []) {
      if (isBrowseable(folder.path)) {
        return realPathOrNull(folder.path) ?? path.resolve(folder.path);
      }
    }
    return browseRoots()[0] ?? PACKAGE_ROOT;
  }

  function browserContext(folder: string): Record<string, unknown> {
    const shortcuts = (config.folders ?? [])
      .filter((folderConfig) => isBrowseable(folderConfig.path))
      .map((folderConfig) => ({
        label: folderConfig.label,
        path: folderConfig.path,
      }));
    let entries: string[] = [];
    try {
      entries = fs.readdirSync(folder);
    } catch {
      entries = [];
    }
    entries.sort((left, right) => left.toLowerCase().localeCompare(right.toLowerCase()));
    const subdirs: { name: string; path: string }[] = [];
    for (const name of entries) {
      if (name.startsWith(".")) {
        continue;
      }
      const candidate = path.join(folder, name);
      if (isBrowseable(candidate)) {
        subdirs.push({ name, path: candidate });
      }
    }
    const parentPath = path.dirname(folder);
    const parent =
      parentPath !== folder && isBrowseable(parentPath) ? parentPath : null;
    return {
      path: folder,
      display_path: displayPath(folder),
      parent,
      subdirs,
      shortcuts,
    };
  }

  function resolveScannerUrl(form: Record<string, string>): string {
    const allowed = scannerChoices().map((choice) => choice.url);
    const scannerUrl = form.scanner || allowed[0] || "";
    if (!allowed.includes(scannerUrl)) {
      throw new FormError("Pick a valid printer.");
    }
    return scannerUrl;
  }

  function resolveFolder(folder: string): string {
    if (!folder || !isValidTarget(folder)) {
      throw new FormError("Pick a valid target folder.");
    }
    return realPathOrNull(folder) ?? path.resolve(folder);
  }

  function jobKey(request: ScanRequest, scannerUrl: string): string {
    const settings = request.settings;
    return JSON.stringify([
      request.name,
      request.folder,
      request.fmt,
      settings.resolution,
      settings.colorMode,
      settings.intent,
      settings.inputSource,
      `${settings.pageWidth}x${settings.pageHeight}`,
      request.ocr,
      request.combine,
      scannerUrl,
    ]);
  }

  function addPage(sid: string, state: SessionState, data: Buffer): string {
    const folder = path.join(sessionRoot, sid);
    fs.mkdirSync(folder, { recursive: true });
    const index = state.counter;
    state.counter += 1;
    const filePath = path.join(folder, `page-${String(index).padStart(4, "0")}.jpg`);
    fs.writeFileSync(filePath, data);
    state.pages.push(filePath);
    return filePath;
  }

  function startNewDocument(state: SessionState, key: string): void {
    for (const page of state.pages) {
      removeFile(page);
    }
    state.pages = [];
    state.jobKey = key;
  }

  function markSaved(state: SessionState, output: string, combined: boolean): void {
    state.output = output;
    if (!combined) {
      for (const page of state.pages) {
        removeFile(page);
      }
      state.pages = [];
      state.jobKey = null;
    }
  }

  function finishFailed(state: SessionState, page: string): void {
    state.pages = state.pages.filter((entry) => entry !== page);
    removeFile(page);
    if (state.pages.length === 0) {
      state.jobKey = null;
    }
  }

  function sendStaticFile(send: SendFn, name: string, contentType: string): void {
    const candidate = path.resolve(STATIC_DIR, name);
    if (!candidate.startsWith(STATIC_DIR + path.sep) || !fs.existsSync(candidate)) {
      send(404, "Not found", "text/plain; charset=utf-8");
      return;
    }
    send(200, fs.readFileSync(candidate), contentType);
  }

  async function handleScan(
    send: SendFn,
    sid: string,
    state: SessionState,
    form: Record<string, string>,
  ): Promise<void> {
    let pageAdded: string | null = null;
    try {
      const scannerUrl = resolveScannerUrl(form);
      const capabilities = await capabilitiesFor(scannerUrl);
      const request = parseScanForm(form, capabilities, config, resolveFolder);
      const data = await scannerFactory(scannerUrl).scan(request.settings);
      const key = jobKey(request, scannerUrl);
      const combined = request.combine && request.fmt === "pdf";
      const newDocument = !combined || state.jobKey !== key;
      const outputOptions: OutputOptions = {
        stem: request.name,
        folder: request.folder,
        fmt: request.fmt,
        ocr: request.ocr,
        ocrLanguages: config.ocr_languages ?? "deu+eng",
        dpi: request.resolution,
        combine: request.combine,
        overwrite: false,
      };
      let output: string;
      let pagesCount: number;
      if (newDocument) {
        startNewDocument(state, key);
        pageAdded = addPage(sid, state, data);
        const saved = await savePagesFn([pageAdded], outputOptions);
        output = saved[0];
        pagesCount = 1;
      } else {
        if (!state.output) {
          throw new PipelineError("Current document path is missing");
        }
        pageAdded = addPage(sid, state, data);
        outputOptions.stem = path.basename(state.output, path.extname(state.output));
        outputOptions.folder = path.dirname(state.output);
        outputOptions.overwrite = true;
        const saved = await savePagesFn([...state.pages], outputOptions);
        output = saved[0];
        pagesCount = state.pages.length;
      }
      markSaved(state, output, combined);
      const status = newDocument ? `Page ${pagesCount} saved` : `Page ${pagesCount} added`;
      send(
        200,
        render("_result.njk", {
          error: null,
          saved: { status, path: displayPath(output) },
        }),
        "text/html; charset=utf-8",
      );
    } catch (error) {
      if (pageAdded) {
        finishFailed(state, pageAdded);
      }
      send(
        200,
        render("_result.njk", { error: errorMessage(error), saved: null }),
        "text/html; charset=utf-8",
      );
    }
  }

  async function handleRequest(
    req: http.IncomingMessage,
    res: http.ServerResponse,
  ): Promise<void> {
    let setCookie: string | null = null;
    const send: SendFn = (status, body, contentType, headers = {}) => {
      const data = Buffer.isBuffer(body) ? body : Buffer.from(body, "utf8");
      const finalHeaders: Record<string, string | number> = {
        "Content-Type": contentType,
        "Content-Length": data.length,
        ...headers,
      };
      if (setCookie) {
        finalHeaders["Set-Cookie"] = setCookie;
      }
      res.writeHead(status, finalHeaders);
      res.end(data);
    };
    const notFound = (): void => send(404, "Not found", "text/plain; charset=utf-8");

    const cookieSid = readCookie(req, "scanbox_sid");
    let sid: string;
    let state: SessionState;
    if (cookieSid && /^[0-9a-f]{16}$/.test(cookieSid) && sessions.has(cookieSid)) {
      sid = cookieSid;
      state = sessions.get(cookieSid) as SessionState;
    } else {
      sid = crypto.randomBytes(8).toString("hex");
      state = { pages: [], counter: 0, jobKey: null, output: null };
      sessions.set(sid, state);
      setCookie = `scanbox_sid=${sid}; Path=/; SameSite=Lax`;
    }

    const url = new URL(req.url ?? "/", "http://localhost");
    const pathname = url.pathname;

    if (req.method === "GET") {
      if (pathname === "/") {
        const scanners = scannerChoices();
        const defaultScanner = scanners[0]?.url ?? "";
        const folders = config.folders ?? [];
        const defaultFolder = folders[0]?.path ?? "";
        let options: FormOptions;
        let loadOptions = false;
        if (defaultScanner) {
          const cached = capabilityCache.get(defaultScanner);
          if (cached && cached.expires > Date.now()) {
            options = buildFormOptions(cached.capabilities, config);
          } else {
            options = buildFormOptions(FALLBACK_CAPABILITIES, config);
            loadOptions = true;
          }
        } else {
          options = buildFormOptions(FALLBACK_CAPABILITIES, config);
        }
        send(
          200,
          render("page.njk", {
            defaultFolder,
            defaultFolderDisplay: displayPath(defaultFolder),
            defaultName: defaultName(),
            scanners,
            defaultScanner,
            options,
            loadOptions,
          }),
          "text/html; charset=utf-8",
        );
        return;
      }
      if (pathname.startsWith("/static/")) {
        let relative: string;
        try {
          relative = decodeURIComponent(pathname.slice("/static/".length));
        } catch {
          notFound();
          return;
        }
        const candidate = path.resolve(STATIC_DIR, relative);
        if (!candidate.startsWith(STATIC_DIR + path.sep) || !fs.existsSync(candidate)) {
          notFound();
          return;
        }
        const contentType =
          STATIC_TYPES[path.extname(candidate).toLowerCase()] ?? "application/octet-stream";
        send(200, fs.readFileSync(candidate), contentType);
        return;
      }
      if (pathname === "/browse") {
        const requested =
          url.searchParams.get("path") ?? url.searchParams.get("folder") ?? "";
        const folder = browseStart(requested);
        send(
          200,
          render("_browser.njk", browserContext(folder)),
          "text/html; charset=utf-8",
        );
        return;
      }
      if (pathname === "/options") {
        const scanners = scannerChoices();
        const allowed = scanners.map((choice) => choice.url);
        let scannerUrl = url.searchParams.get("scanner") ?? "";
        if (!allowed.includes(scannerUrl)) {
          scannerUrl = allowed[0] ?? "";
        }
        const options = scannerUrl
          ? await optionsFor(scannerUrl)
          : buildFormOptions(FALLBACK_CAPABILITIES, config);
        send(
          200,
          render("_options.njk", { options }),
          "text/html; charset=utf-8",
        );
        return;
      }
      if (pathname === "/document") {
        if (!state.output || !fs.existsSync(state.output)) {
          notFound();
          return;
        }
        const contentType =
          DOCUMENT_TYPES[path.extname(state.output).toLowerCase()] ??
          "application/octet-stream";
        const fileName = path.basename(state.output).replace(/"/g, "");
        send(200, fs.readFileSync(state.output), contentType, {
          "Content-Disposition": `inline; filename="${fileName}"`,
        });
        return;
      }
      if (pathname === "/api/instance") {
        send(
          200,
          JSON.stringify({ name: "Scanbox", pid: process.pid }),
          "application/json; charset=utf-8",
        );
        return;
      }
      if (pathname === "/manifest.webmanifest") {
        sendStaticFile(send, "manifest.webmanifest", "application/manifest+json; charset=utf-8");
        return;
      }
      if (pathname === "/sw.js") {
        sendStaticFile(send, "sw.js", "text/javascript; charset=utf-8");
        return;
      }
      notFound();
      return;
    }

    if (req.method === "POST") {
      if (pathname !== "/scan") {
        notFound();
        return;
      }
      const body = await readBody(req);
      await handleScan(send, sid, state, parseFormBody(body));
      return;
    }

    notFound();
  }

  return http.createServer((req, res) => {
    handleRequest(req, res).catch((error) => {
      console.error("scanbox request failed:", error);
      if (!res.headersSent) {
        res.writeHead(500, { "Content-Type": "text/plain; charset=utf-8" });
      }
      res.end("Internal server error");
    });
  });
}
