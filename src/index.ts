export const VERSION = "0.2.1";

export { EscLScanner, ScanError, A4_WIDTH, A4_HEIGHT } from "./scanner.js";
export type {
  Capabilities,
  ScanSettings,
  ResolvedScanSettings,
  ScannerOptions,
} from "./scanner.js";

export {
  buildFormOptions,
  parseScanForm,
  FormError,
  FALLBACK_CAPABILITIES,
} from "./form-model.js";
export type {
  FieldOption,
  FormOptions,
  ScanRequest,
  ConfigLike,
} from "./form-model.js";

export { savePages, PipelineError } from "./pipeline.js";
export type { OutputOptions, OutputFormat } from "./pipeline.js";

export { createServer, loadConfig } from "./app.js";
