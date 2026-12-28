import http from "node:http";
import https from "node:https";

import { XMLParser, XMLValidator } from "fast-xml-parser";

export const A4_WIDTH = 2480;
export const A4_HEIGHT = 3508;
export const BUSY_RETRY_SECONDS = 15;
export const BUSY_RETRY_DELAY = 0.25;

const SCAN_NAMESPACE = "http://schemas.hp.com/imaging/escl/2011/05/03";
const PWG_NAMESPACE = "http://www.pwg.org/schemas/2010/12/sm";
const DEFAULT_MIN_DIMENSION = 0;
const DEFAULT_MAX_DIMENSION = 1;
const DEFAULT_TIMEOUT_MS = 90_000;
const DEFAULT_CAPABILITIES_TIMEOUT_MS = 4_000;
const DEFAULT_BUSY_RETRY_MS = BUSY_RETRY_SECONDS * 1000;
const DEFAULT_BUSY_RETRY_DELAY_MS = BUSY_RETRY_DELAY * 1000;

export class ScanError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "ScanError";
  }
}

export interface Capabilities {
  makeAndModel: string;
  resolutions: number[];
  colorModes: string[];
  inputSources: string[];
  intents: string[];
  contentTypes: string[];
  documentFormats: string[];
  minWidth: number;
  maxWidth: number;
  minHeight: number;
  maxHeight: number;
  supportsDuplex: boolean;
}

export interface ScanSettings {
  resolution?: number;
  colorMode?: string;
  pageWidth?: number;
  pageHeight?: number;
  compression?: number;
  intent?: string;
  inputSource?: string;
}

export type ResolvedScanSettings = Required<ScanSettings>;

export interface ScannerOptions {
  timeoutMs?: number;
  capabilitiesTimeoutMs?: number;
  busyRetryMs?: number;
  busyRetryDelayMs?: number;
}

const DEFAULT_SETTINGS: ResolvedScanSettings = {
  resolution: 300,
  colorMode: "RGB24",
  pageWidth: A4_WIDTH,
  pageHeight: A4_HEIGHT,
  compression: 25,
  intent: "Document",
  inputSource: "Platen",
};

interface XmlElement {
  name: string;
  value: unknown;
}

function resolveSettings(settings?: ScanSettings): ResolvedScanSettings {
  return {
    resolution: settings?.resolution === undefined ? DEFAULT_SETTINGS.resolution : settings.resolution,
    colorMode: settings?.colorMode === undefined ? DEFAULT_SETTINGS.colorMode : settings.colorMode,
    pageWidth: settings?.pageWidth === undefined ? DEFAULT_SETTINGS.pageWidth : settings.pageWidth,
    pageHeight:
      settings?.pageHeight === undefined ? DEFAULT_SETTINGS.pageHeight : settings.pageHeight,
    compression:
      settings?.compression === undefined ? DEFAULT_SETTINGS.compression : settings.compression,
    intent: settings?.intent === undefined ? DEFAULT_SETTINGS.intent : settings.intent,
    inputSource:
      settings?.inputSource === undefined ? DEFAULT_SETTINGS.inputSource : settings.inputSource,
  };
}

function describeValue(value: unknown): string {
  return typeof value === "string" ? JSON.stringify(value) : String(value);
}

function requirePositiveInteger(name: string, value: unknown): void {
  if (typeof value !== "number" || !Number.isInteger(value) || value <= 0) {
    throw new Error(`${name} must be a positive integer, got ${describeValue(value)}`);
  }
}

function requireNonEmptyString(name: string, value: unknown): void {
  if (typeof value !== "string" || value.trim().length === 0) {
    throw new Error(`${name} must be a non-empty string, got ${describeValue(value)}`);
  }
}

function validateSettings(settings: ResolvedScanSettings): void {
  requirePositiveInteger("resolution", settings.resolution);
  requirePositiveInteger("pageWidth", settings.pageWidth);
  requirePositiveInteger("pageHeight", settings.pageHeight);
  requirePositiveInteger("compression", settings.compression);
  requireNonEmptyString("colorMode", settings.colorMode);
  requireNonEmptyString("intent", settings.intent);
  requireNonEmptyString("inputSource", settings.inputSource);
}

function escapeXml(value: string | number): string {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;");
}

function buildSettingsXml(settings: ResolvedScanSettings): string {
  return `<?xml version="1.0" encoding="UTF-8"?>
<scan:ScanSettings xmlns:scan="${SCAN_NAMESPACE}" xmlns:pwg="${PWG_NAMESPACE}">
  <pwg:Version>2.6</pwg:Version>
  <scan:Intent>${escapeXml(settings.intent)}</scan:Intent>
  <pwg:ScanRegions>
    <pwg:ScanRegion>
      <pwg:Height>${escapeXml(settings.pageHeight)}</pwg:Height>
      <pwg:Width>${escapeXml(settings.pageWidth)}</pwg:Width>
      <pwg:XOffset>0</pwg:XOffset>
      <pwg:YOffset>0</pwg:YOffset>
    </pwg:ScanRegion>
  </pwg:ScanRegions>
  <pwg:InputSource>${escapeXml(settings.inputSource)}</pwg:InputSource>
  <scan:ColorMode>${escapeXml(settings.colorMode)}</scan:ColorMode>
  <scan:XResolution>${escapeXml(settings.resolution)}</scan:XResolution>
  <scan:YResolution>${escapeXml(settings.resolution)}</scan:YResolution>
  <pwg:DocumentFormat>image/jpeg</pwg:DocumentFormat>
  <scan:DocumentFormatExt>image/jpeg</scan:DocumentFormatExt>
  <scan:CompressionFactor>${escapeXml(settings.compression)}</scan:CompressionFactor>
</scan:ScanSettings>
`;
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function toArray(value: unknown): unknown[] {
  if (value === undefined || value === null) return [];
  return Array.isArray(value) ? value : [value];
}

function collectElements(name: string, value: unknown, out: XmlElement[]): void {
  if (Array.isArray(value)) {
    for (const item of value) collectElements(name, item, out);
    return;
  }
  out.push({ name, value });
  if (!isRecord(value)) return;
  for (const [childName, rawChild] of Object.entries(value)) {
    if (childName === "#text" || childName.startsWith("@_")) continue;
    for (const child of toArray(rawChild)) collectElements(childName, child, out);
  }
}

function descendants(element: XmlElement): XmlElement[] {
  const out: XmlElement[] = [];
  collectElements(element.name, element.value, out);
  return out;
}

function textOf(value: unknown): string | undefined {
  if (typeof value === "string") return value.trim();
  if (typeof value === "number" || typeof value === "boolean") return String(value).trim();
  if (isRecord(value) && "#text" in value) return textOf(value["#text"]);
  return undefined;
}

function elementChildren(element: XmlElement): XmlElement[] {
  if (!isRecord(element.value)) return [];
  const children: XmlElement[] = [];
  for (const [name, raw] of Object.entries(element.value)) {
    if (name === "#text" || name.startsWith("@_")) continue;
    for (const value of toArray(raw)) children.push({ name, value });
  }
  return children;
}

function childText(element: XmlElement, name: string): string | undefined {
  const child = elementChildren(element).find((candidate) => candidate.name === name);
  if (!child) return undefined;
  return textOf(child.value) ?? "";
}

function parseInteger(text: string): number | null {
  const trimmed = text.trim();
  if (!/^[+-]?\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  return Number.isNaN(parsed) ? null : parsed;
}

function childInteger(element: XmlElement, name: string, fallback: number): number {
  const text = childText(element, name);
  if (text === undefined) return fallback;
  const parsed = parseInteger(text);
  return parsed === null ? fallback : parsed;
}

function collectValues(containers: XmlElement[], names: ReadonlySet<string>): string[] {
  const values: string[] = [];
  const seen = new Set<string>();
  for (const container of containers) {
    for (const item of descendants(container)) {
      if (!names.has(item.name)) continue;
      const text = textOf(item.value) ?? "";
      if (text && !seen.has(text)) {
        seen.add(text);
        values.push(text);
      }
    }
  }
  return values;
}

function resolutionValue(item: XmlElement): number | null {
  const xText = childText(item, "XResolution");
  if (xText === undefined) return null;
  const x = parseInteger(xText);
  if (x === null || x <= 0) return null;
  const yText = childText(item, "YResolution");
  if (yText !== undefined) {
    const y = parseInteger(yText);
    if (y === null || y !== x) return null;
  }
  return x;
}

function collectResolutions(capsElements: XmlElement[]): number[] {
  const resolutions = new Set<number>();
  for (const caps of capsElements) {
    for (const item of descendants(caps)) {
      if (item.name !== "DiscreteResolution") continue;
      const value = resolutionValue(item);
      if (value !== null) resolutions.add(value);
    }
  }
  return [...resolutions].sort((a, b) => a - b);
}

function dimensions(capsElements: XmlElement[]): [number, number, number, number] {
  if (capsElements.length === 0) {
    return [
      DEFAULT_MIN_DIMENSION,
      DEFAULT_MAX_DIMENSION,
      DEFAULT_MIN_DIMENSION,
      DEFAULT_MAX_DIMENSION,
    ];
  }
  const minWidth = Math.min(
    ...capsElements.map((caps) => childInteger(caps, "MinWidth", DEFAULT_MIN_DIMENSION)),
  );
  const maxWidth = Math.max(
    ...capsElements.map((caps) => childInteger(caps, "MaxWidth", DEFAULT_MAX_DIMENSION)),
  );
  const minHeight = Math.min(
    ...capsElements.map((caps) => childInteger(caps, "MinHeight", DEFAULT_MIN_DIMENSION)),
  );
  const maxHeight = Math.max(
    ...capsElements.map((caps) => childInteger(caps, "MaxHeight", DEFAULT_MAX_DIMENSION)),
  );
  return [minWidth, maxWidth, minHeight, maxHeight];
}

function findMakeAndModel(elements: XmlElement[]): string {
  for (const element of elements) {
    if (element.name !== "MakeAndModel") continue;
    const text = textOf(element.value) ?? "";
    if (text) return text;
  }
  return "";
}

function collectInputSources(localNames: string[]): string[] {
  const sources: string[] = [];
  if (localNames.some((name) => name.includes("Platen"))) sources.push("Platen");
  if (localNames.some((name) => name.includes("Adf") || name.includes("Feeder"))) {
    sources.push("Feeder");
  }
  return sources;
}

function parseCapabilities(root: XmlElement): Capabilities {
  const elements = descendants(root);
  const makeAndModel = findMakeAndModel(elements);
  if (!makeAndModel) {
    throw new ScanError("Scanner capabilities are incomplete: missing MakeAndModel");
  }
  const capsElements = elements.filter((element) => element.name.endsWith("InputCaps"));
  const resolutions = collectResolutions(capsElements);
  const colorModes = collectValues(capsElements, new Set(["ColorMode"]));
  if (resolutions.length === 0 || colorModes.length === 0) {
    throw new ScanError("Scanner capabilities are incomplete: missing resolutions or color modes");
  }
  const localNames = elements.map((element) => element.name);
  const [minWidth, maxWidth, minHeight, maxHeight] = dimensions(capsElements);
  return {
    makeAndModel,
    resolutions,
    colorModes,
    inputSources: collectInputSources(localNames),
    intents: collectValues([root], new Set(["Intent"])),
    contentTypes: collectValues(capsElements, new Set(["ContentType"])),
    documentFormats: collectValues(
      capsElements,
      new Set(["DocumentFormat", "DocumentFormatExt"]),
    ),
    minWidth,
    maxWidth,
    minHeight,
    maxHeight,
    supportsDuplex: localNames.some((name) => name.includes("Duplex")),
  };
}

function extractRoot(parsed: unknown): XmlElement | undefined {
  if (!isRecord(parsed)) return undefined;
  for (const [name, value] of Object.entries(parsed)) {
    if (name === "?xml" || name === "#text") continue;
    return { name, value };
  }
  return undefined;
}

function parseCapabilitiesXml(xml: string, url: string): Capabilities {
  const validation = XMLValidator.validate(xml);
  if (validation !== true) {
    throw new ScanError(`Capabilities parse failed for ${url}: ${validation.err.msg}`);
  }
  let parsed: unknown;
  try {
    parsed = new XMLParser({ removeNSPrefix: true, parseTagValue: false }).parse(xml);
  } catch (error) {
    throw new ScanError(`Capabilities parse failed for ${url}: ${errorMessage(error)}`);
  }
  const root = extractRoot(parsed);
  if (!root) {
    throw new ScanError(`Capabilities parse failed for ${url}: missing root element`);
  }
  return parseCapabilities(root);
}

interface HttpResponse {
  status: number;
  headers: http.IncomingHttpHeaders;
  body: Buffer;
}

function httpRequest(
  url: string,
  options: {
    method?: string;
    headers?: Record<string, string>;
    body?: string | Buffer;
    timeoutMs: number;
  },
): Promise<HttpResponse> {
  return new Promise((resolve, reject) => {
    const parsed = new URL(url);
    const client = parsed.protocol === "https:" ? https : http;
    const body = options.body;
    const headers: Record<string, string> = { ...(options.headers ?? {}) };
    if (body !== undefined) {
      headers["Content-Length"] = String(Buffer.byteLength(body));
    }
    const request = client.request(
      parsed,
      { method: options.method ?? "GET", headers, timeout: options.timeoutMs },
      (response) => {
        const chunks: Buffer[] = [];
        response.on("data", (chunk: Buffer) => chunks.push(chunk));
        response.on("end", () =>
          resolve({
            status: response.statusCode ?? 0,
            headers: response.headers,
            body: Buffer.concat(chunks),
          }),
        );
        response.on("error", reject);
      },
    );
    request.on("timeout", () => request.destroy(new Error("request timed out")));
    request.on("error", reject);
    if (body !== undefined) {
      request.write(body);
    }
    request.end();
  });
}

function headerValue(
  headers: http.IncomingHttpHeaders,
  name: string,
): string | undefined {
  const value = headers[name];
  if (Array.isArray(value)) {
    return value[0];
  }
  return value;
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

async function discardBody(response: Response): Promise<void> {
  try {
    await response.body?.cancel();
  } catch {
    // Response bodies on status-only replies are not needed.
  }
}

function resolveJobUrl(location: string, baseUrl: string): string {
  try {
    return new URL(location, `${baseUrl}/`).toString();
  } catch (error) {
    throw new ScanError(`Scan job creation failed: invalid Location header: ${errorMessage(error)}`);
  }
}

export class EscLScanner {
  private readonly baseUrl: string;
  private readonly timeoutMs: number;
  private readonly capabilitiesTimeoutMs: number;
  private readonly busyRetryMs: number;
  private readonly busyRetryDelayMs: number;

  constructor(baseUrl: string, options: ScannerOptions = {}) {
    this.baseUrl = baseUrl.replace(/\/+$/, "");
    this.timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    this.capabilitiesTimeoutMs =
      options.capabilitiesTimeoutMs ?? DEFAULT_CAPABILITIES_TIMEOUT_MS;
    this.busyRetryMs = options.busyRetryMs ?? DEFAULT_BUSY_RETRY_MS;
    this.busyRetryDelayMs = options.busyRetryDelayMs ?? DEFAULT_BUSY_RETRY_DELAY_MS;
  }

  async capabilities(): Promise<Capabilities> {
    const url = `${this.baseUrl}/ScannerCapabilities`;
    let response: HttpResponse;
    try {
      response = await httpRequest(url, {
        timeoutMs: Math.min(this.timeoutMs, this.capabilitiesTimeoutMs),
      });
    } catch (error) {
      throw new ScanError(`Capabilities fetch failed for ${url}: ${errorMessage(error)}`);
    }
    if (response.status !== 200) {
      throw new ScanError(`Capabilities fetch failed: HTTP ${response.status} from ${url}`);
    }
    return parseCapabilitiesXml(response.body.toString("utf8"), url);
  }

  async scan(settings?: ScanSettings): Promise<Buffer> {
    const resolved = resolveSettings(settings);
    validateSettings(resolved);
    const jobUrl = await this.createJob(resolved);
    try {
      return await this.fetchDocument(jobUrl);
    } finally {
      await this.deleteJob(jobUrl);
    }
  }

  private async createJob(settings: ResolvedScanSettings): Promise<string> {
    const url = `${this.baseUrl}/ScanJobs`;
    const body = buildSettingsXml(settings);
    const deadline = Date.now() + this.busyRetryMs;
    while (true) {
      let response: HttpResponse;
      try {
        response = await httpRequest(url, {
          method: "POST",
          headers: { "Content-Type": "text/xml", Accept: "*/*" },
          body,
          timeoutMs: this.timeoutMs,
        });
      } catch (error) {
        throw new ScanError(`Scan job creation failed for ${url}: ${errorMessage(error)}`);
      }
      if (response.status === 503 && Date.now() < deadline) {
        await sleep(this.busyRetryDelayMs);
        continue;
      }
      if (response.status !== 201) {
        throw new ScanError(
          `Scan job creation failed: unexpected HTTP ${response.status} from ${url}, expected 201`,
        );
      }
      const location = headerValue(response.headers, "location");
      if (!location) {
        throw new ScanError("Scan job creation failed: missing Location header");
      }
      return resolveJobUrl(location, this.baseUrl);
    }
  }

  private async fetchDocument(jobUrl: string): Promise<Buffer> {
    const url = `${jobUrl.replace(/\/+$/, "")}/NextDocument`;
    let response: HttpResponse;
    try {
      response = await httpRequest(url, { timeoutMs: this.timeoutMs });
    } catch (error) {
      throw new ScanError(`Document fetch failed for ${url}: ${errorMessage(error)}`);
    }
    if (response.status !== 200) {
      throw new ScanError(`Document fetch failed: HTTP ${response.status} from ${url}`);
    }
    return response.body;
  }

  private async deleteJob(jobUrl: string): Promise<void> {
    try {
      await httpRequest(jobUrl, { method: "DELETE", timeoutMs: this.timeoutMs });
    } catch {
      // Job cleanup is best-effort.
    }
  }
}
