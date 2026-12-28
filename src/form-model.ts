import type { Capabilities, ResolvedScanSettings } from "./scanner.js";

export interface FieldOption {
  value: string;
  label: string;
}

export interface FormOptions {
  resolution: FieldOption[];
  colorMode: FieldOption[];
  inputSource: FieldOption[];
  intent: FieldOption[];
  pageSize: FieldOption[];
  format: FieldOption[];
  defaultResolution: string;
  defaultColorMode: string;
  defaultInputSource: string;
  defaultIntent: string;
  defaultPageSize: string;
  defaultFormat: string;
  ocrLabel: string;
  capabilitiesNotice: string | null;
  makeAndModel: string;
}

export interface ConfigLike {
  default_dpi?: number;
  ocr_languages?: string;
}

export class FormError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "FormError";
  }
}

export const FALLBACK_CAPABILITIES: Capabilities = {
  makeAndModel: "",
  resolutions: [100, 200, 300, 600],
  colorModes: ["RGB24", "Grayscale8", "BlackAndWhite1"],
  inputSources: ["Platen"],
  intents: ["Document", "Photo", "TextAndGraphic"],
  contentTypes: [],
  documentFormats: ["image/jpeg"],
  minWidth: 8,
  maxWidth: 2480,
  minHeight: 8,
  maxHeight: 3508,
  supportsDuplex: false,
};

const FORMAT_LABELS: ReadonlyArray<readonly [string, string]> = [
  ["pdf", "PDF"],
  ["jpg", "JPG"],
];
const OUTPUT_FORMATS = new Set(FORMAT_LABELS.map(([value]) => value));

const COLOR_LABELS: Record<string, string> = {
  RGB24: "Colour",
  Grayscale8: "Grayscale",
  BlackAndWhite1: "Black & white",
};

const SOURCE_LABELS: Record<string, string> = {
  Platen: "Flatbed",
  Feeder: "Document feeder",
};

const INTENT_LABELS: Record<string, string> = {
  Document: "Document",
  Photo: "Photo",
  TextAndGraphic: "Text & graphics",
  Preview: "Preview (fast)",
};

const LANGUAGE_LABELS: Record<string, string> = {
  deu: "German",
  eng: "English",
  fra: "French",
  spa: "Spanish",
  ita: "Italian",
  nld: "Dutch",
  pol: "Polish",
  por: "Portuguese",
  rus: "Russian",
  tur: "Turkish",
  ukr: "Ukrainian",
};

const PAPER_SIZES: ReadonlyArray<readonly [string, number, number]> = [
  ["A4", 2480, 3508],
  ["Letter", 2550, 3300],
  ["A5", 1748, 2480],
];

const NAME_RE = /^[A-Za-z0-9 _.\-]+$/;
const NAME_ERROR = "Name may only contain letters, digits, spaces, '.', '_' and '-'.";

export interface ScanRequest {
  name: string;
  folder: string;
  fmt: "pdf" | "jpg";
  ocr: boolean;
  combine: boolean;
  resolution: number;
  settings: ResolvedScanSettings;
}

export function buildFormOptions(
  capabilities: Capabilities,
  config: ConfigLike,
  opts: { notice?: string | null } = {},
): FormOptions {
  const resolutions = normalizeResolutions(capabilities.resolutions);
  const colors = nonEmptyOr(capabilities.colorModes, ["RGB24"]);
  const sources = nonEmptyOr(capabilities.inputSources, ["Platen"]);
  const intents = nonEmptyOr(capabilities.intents, ["Document"]);
  const sizes = pageSizeOptions(capabilities);
  const preferredDpi = preferredResolution(config.default_dpi);
  return {
    resolution: resolutions.map((resolution) => ({
      value: String(resolution),
      label: `${resolution} dpi`,
    })),
    colorMode: colors.map((color) => ({ value: color, label: COLOR_LABELS[color] ?? color })),
    inputSource: sources.map((source) => ({
      value: source,
      label: SOURCE_LABELS[source] ?? source,
    })),
    intent: intents.map((intent) => ({ value: intent, label: INTENT_LABELS[intent] ?? intent })),
    pageSize: sizes,
    format: FORMAT_LABELS.map(([value, label]) => ({ value, label })),
    defaultResolution: String(closestResolution(resolutions, preferredDpi)),
    defaultColorMode: colors.includes("RGB24") ? "RGB24" : colors[0]!,
    defaultInputSource: sources.includes("Platen") ? "Platen" : sources[0]!,
    defaultIntent: intents.includes("Document") ? "Document" : intents[0]!,
    defaultPageSize: sizes[0]!.value,
    defaultFormat: "pdf",
    ocrLabel: ocrLabel(config.ocr_languages ?? "deu+eng"),
    capabilitiesNotice: opts.notice ?? null,
    makeAndModel: capabilities.makeAndModel,
  };
}

export function parseScanForm(
  form: Record<string, string | undefined>,
  capabilities: Capabilities,
  config: ConfigLike,
  folderResolver: (folder: string) => string,
): ScanRequest {
  const name = (form.name ?? "").trim();
  if (!isValidName(name)) {
    throw new FormError(NAME_ERROR);
  }
  const folder = folderResolver(form.folder ?? "");
  const fmt = form.fmt ?? "pdf";
  if (!OUTPUT_FORMATS.has(fmt)) {
    throw new FormError("Unsupported format.");
  }
  const resolution = parseResolution(form.dpi, capabilities);
  const colorMode = parseChoice(
    form.color,
    capabilities.colorModes,
    ["RGB24"],
    "Unsupported colour.",
  );
  const inputSource = parseChoice(
    form.input_source,
    capabilities.inputSources,
    ["Platen"],
    "Unsupported input source.",
  );
  const intent = parseChoice(form.intent, capabilities.intents, ["Document"], "Unsupported scan mode.");
  const sizes = pageSizeOptions(capabilities);
  const pageSize = form.page_size || sizes[0]!.value;
  const { pageWidth, pageHeight } = parsePageSize(pageSize, sizes);
  const settings: ResolvedScanSettings = {
    resolution,
    colorMode,
    pageWidth,
    pageHeight,
    compression: 25,
    intent,
    inputSource,
  };
  return {
    name,
    folder,
    fmt: fmt as "pdf" | "jpg",
    ocr: Object.prototype.hasOwnProperty.call(form, "ocr"),
    combine: Object.prototype.hasOwnProperty.call(form, "combine"),
    resolution,
    settings,
  };
}

function normalizeResolutions(resolutions: number[]): number[] {
  const unique = [...new Set(resolutions.filter((r) => Number.isInteger(r) && r > 0))].sort(
    (a, b) => a - b,
  );
  return unique.length > 0 ? unique : [300];
}

function preferredResolution(defaultDpi: number | undefined): number {
  const value = defaultDpi ?? 300;
  return Number.isFinite(value) ? Math.trunc(value) : 300;
}

function closestResolution(resolutions: number[], preferred: number): number {
  if (resolutions.includes(preferred)) return preferred;
  const lower = resolutions.filter((resolution) => resolution <= preferred);
  return lower.length > 0 ? Math.max(...lower) : Math.min(...resolutions);
}

function nonEmptyOr(values: string[], fallback: string[]): string[] {
  const filtered = values.filter((value) => Boolean(value));
  return filtered.length > 0 ? filtered : [...fallback];
}

function fits(capabilities: Capabilities, width: number, height: number): boolean {
  return (
    capabilities.minWidth <= width &&
    width <= capabilities.maxWidth &&
    capabilities.minHeight <= height &&
    height <= capabilities.maxHeight
  );
}

function roundHalfEven(value: number): number {
  const lower = Math.floor(value);
  const fraction = value - lower;
  if (fraction > 0.5) return lower + 1;
  if (fraction < 0.5) return lower;
  return lower % 2 === 0 ? lower : lower + 1;
}

function millimetres(units: number): number {
  return roundHalfEven((units / 300) * 25.4);
}

function pageSizeOptions(capabilities: Capabilities): FieldOption[] {
  const options: FieldOption[] = [];
  for (const [name, width, height] of PAPER_SIZES) {
    if (fits(capabilities, width, height)) {
      options.push({
        value: `${width}x${height}`,
        label: `${name} (${millimetres(width)} × ${millimetres(height)} mm)`,
      });
    }
  }
  const { maxWidth, maxHeight } = capabilities;
  const maxValue = `${maxWidth}x${maxHeight}`;
  if (maxWidth > 0 && maxHeight > 0 && !options.some((option) => option.value === maxValue)) {
    options.push({
      value: maxValue,
      label: `Maximum (${millimetres(maxWidth)} × ${millimetres(maxHeight)} mm)`,
    });
  }
  if (options.length === 0) {
    options.push({ value: "2480x3508", label: "A4 (210 × 297 mm)" });
  }
  return options;
}

function ocrLabel(languages: string): string {
  const parts = languages
    .split("+")
    .map((part) => part.trim())
    .filter((part) => part.length > 0);
  if (parts.length === 0) return "OCR";
  const names = parts.map((part) => LANGUAGE_LABELS[part] ?? part);
  return `OCR (${names.join(" + ")})`;
}

function isValidName(name: string): boolean {
  return (
    name.length > 0 && name.length <= 120 && !name.startsWith(".") && NAME_RE.test(name)
  );
}

function parseStrictInteger(text: string): number | null {
  const trimmed = text.trim();
  if (!/^[+-]?\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  return Number.isNaN(parsed) ? null : parsed;
}

function parseResolution(rawDpi: string | undefined, capabilities: Capabilities): number {
  const allowed = capabilities.resolutions.filter((r) => Number.isInteger(r) && r > 0);
  const resolutions = allowed.length > 0 ? allowed : [300];
  const parsed = parseStrictInteger(rawDpi ?? "");
  if (parsed === null || !resolutions.includes(parsed)) {
    throw new FormError("Unsupported quality.");
  }
  return parsed;
}

function parseChoice(
  raw: string | undefined,
  values: string[],
  preferred: string[],
  errorMessage: string,
): string {
  const allowed = nonEmptyOr(values, preferred);
  const fallback = preferred.find((candidate) => allowed.includes(candidate)) ?? allowed[0]!;
  const choice = raw || fallback;
  if (!allowed.includes(choice)) {
    throw new FormError(errorMessage);
  }
  return choice;
}

function parsePageSize(
  pageSize: string,
  sizes: FieldOption[],
): { pageWidth: number; pageHeight: number } {
  if (!sizes.some((option) => option.value === pageSize)) {
    throw new FormError("Unsupported page size.");
  }
  const separator = pageSize.indexOf("x");
  if (separator < 0) {
    throw new FormError("Unsupported page size.");
  }
  const pageWidth = parseStrictInteger(pageSize.slice(0, separator));
  const pageHeight = parseStrictInteger(pageSize.slice(separator + 1));
  if (pageWidth === null || pageHeight === null) {
    throw new FormError("Unsupported page size.");
  }
  return { pageWidth, pageHeight };
}
