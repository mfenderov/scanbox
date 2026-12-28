import { statSync } from "node:fs";
import type { Server } from "node:http";
import { homedir } from "node:os";
import path from "node:path";

const VERSION = "0.1.1";
const DEFAULT_HOST = "127.0.0.1";
const DEFAULT_PORT = 8765;

const USAGE = `usage: scanbox [--config PATH] [--host HOST] [--port PORT] [--version] [--help]

Tiny local web UI and library for eSCL network scanners

options:
  --config PATH  path to config JSON (default: SCANBOX_CONFIG, else ~/.config/scanbox/config.json)
  --host HOST    bind address (default: 127.0.0.1)
  --port PORT    bind port (default: 8765)
  --version      print version and exit
  -h, --help     show this help and exit`;

interface CliOptions {
  config?: string;
  host: string;
  port: number;
  help: boolean;
  version: boolean;
}

interface FlagDefinition {
  takesValue: boolean;
  apply(options: CliOptions, value: string): void;
}

class ArgumentError extends Error {}

const FLAGS: Record<string, FlagDefinition> = {
  "--help": {
    takesValue: false,
    apply: (options) => {
      options.help = true;
    },
  },
  "-h": {
    takesValue: false,
    apply: (options) => {
      options.help = true;
    },
  },
  "--version": {
    takesValue: false,
    apply: (options) => {
      options.version = true;
    },
  },
  "--config": {
    takesValue: true,
    apply: (options, value) => {
      options.config = value;
    },
  },
  "--host": {
    takesValue: true,
    apply: (options, value) => {
      options.host = value;
    },
  },
  "--port": {
    takesValue: true,
    apply: (options, value) => {
      options.port = parsePort(value);
    },
  },
};

interface ParsedArg {
  name: string;
  inlineValue?: string;
}

function defaultCliOptions(): CliOptions {
  return {
    host: DEFAULT_HOST,
    port: DEFAULT_PORT,
    help: false,
    version: false,
  };
}

function splitFlag(arg: string): ParsedArg {
  const equals = arg.indexOf("=");
  if (equals === -1) {
    return { name: arg };
  }
  return { name: arg.slice(0, equals), inlineValue: arg.slice(equals + 1) };
}

function parsePort(raw: string): number {
  if (!/^\d+$/.test(raw)) {
    throw new ArgumentError(`invalid port: ${raw}`);
  }
  const port = Number(raw);
  if (port > 65535) {
    throw new ArgumentError(`invalid port: ${raw}`);
  }
  return port;
}

function parseArgs(argv: string[]): CliOptions {
  const options = defaultCliOptions();
  let index = 0;
  while (index < argv.length) {
    const { name, inlineValue } = splitFlag(argv[index]);
    const definition = FLAGS[name];
    if (!definition) {
      throw new ArgumentError(`unrecognized argument: ${argv[index]}`);
    }
    if (!definition.takesValue) {
      if (inlineValue !== undefined) {
        throw new ArgumentError(`unrecognized argument: ${argv[index]}`);
      }
      definition.apply(options, "");
      index += 1;
      continue;
    }
    const value = inlineValue ?? argv[index + 1];
    if (value === undefined) {
      throw new ArgumentError(`argument ${name}: expected one argument`);
    }
    definition.apply(options, value);
    index += inlineValue === undefined ? 2 : 1;
  }
  return options;
}

function expandHome(filePath: string): string {
  if (filePath === "~") {
    return homedir();
  }
  if (filePath.startsWith("~/")) {
    return path.join(homedir(), filePath.slice(2));
  }
  return filePath;
}

function defaultConfigPath(): string {
  const envPath = process.env.SCANBOX_CONFIG;
  if (envPath) {
    return expandHome(envPath);
  }
  return path.join(homedir(), ".config", "scanbox", "config.json");
}

function isFile(filePath: string): boolean {
  try {
    return statSync(filePath).isFile();
  } catch {
    return false;
  }
}

interface AppModule {
  loadConfig(configPath: string): unknown;
  createServer(config: unknown): Server;
}

async function loadAppModule(): Promise<AppModule> {
  const app = await import("./app.js");
  return app as unknown as AppModule;
}

function listen(server: Server, port: number, host: string): Promise<void> {
  return new Promise((resolve, reject) => {
    const onError = (error: Error) => reject(error);
    server.once("error", onError);
    server.listen(port, host, () => {
      server.off("error", onError);
      resolve();
    });
  });
}

function closeServer(server: Server): Promise<void> {
  return new Promise((resolve) => {
    server.close(() => resolve());
    server.closeIdleConnections?.();
  });
}

async function waitForShutdownSignal(server: Server): Promise<void> {
  await new Promise<void>((resolve) => {
    const stop = () => {
      process.off("SIGINT", stop);
      process.off("SIGTERM", stop);
      resolve();
    };
    process.once("SIGINT", stop);
    process.once("SIGTERM", stop);
  });
  await closeServer(server);
}

function isAddrInUse(error: unknown): boolean {
  return (
    typeof error === "object" &&
    error !== null &&
    (error as NodeJS.ErrnoException).code === "EADDRINUSE"
  );
}

function probeHost(host: string): string {
  if (host === "0.0.0.0" || host === "") {
    return "127.0.0.1";
  }
  if (host === "::") {
    return "[::1]";
  }
  if (host.includes(":") && !host.startsWith("[")) {
    return `[${host}]`;
  }
  return host;
}

async function isScanboxRunning(host: string, port: number): Promise<boolean> {
  try {
    const response = await fetch(
      `http://${probeHost(host)}:${port}/manifest.webmanifest`,
      { signal: AbortSignal.timeout(1500) },
    );
    if (!response.ok) {
      return false;
    }
    const manifest = (await response.json()) as { name?: string };
    return manifest.name === "Scanbox";
  } catch {
    return false;
  }
}

async function runServer(
  configPath: string,
  options: CliOptions,
): Promise<number> {
  let server: Server;
  try {
    const { loadConfig, createServer } = await loadAppModule();
    const config = loadConfig(configPath);
    server = createServer(config);
    await listen(server, options.port, options.host);
  } catch (error) {
    if (isAddrInUse(error) && (await isScanboxRunning(options.host, options.port))) {
      console.log(
        `Scanbox is already running at http://${options.host}:${options.port}`,
      );
      return 0;
    }
    console.error(`scanbox: ${errorMessage(error)}`);
    return 1;
  }
  console.log(`Scanbox running at http://${options.host}:${options.port}`);
  await waitForShutdownSignal(server);
  return 0;
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error);
}

export async function main(argv: string[] = process.argv.slice(2)): Promise<number> {
  let options: CliOptions;
  try {
    options = parseArgs(argv);
  } catch (error) {
    if (!(error instanceof ArgumentError)) {
      throw error;
    }
    console.error(`scanbox: ${error.message}`);
    console.error("Try 'scanbox --help' for more information.");
    return 2;
  }
  if (options.help) {
    console.log(USAGE);
    return 0;
  }
  if (options.version) {
    console.log(`scanbox ${VERSION}`);
    return 0;
  }
  const rawConfigPath = options.config ?? defaultConfigPath();
  const configPath = path.resolve(expandHome(rawConfigPath));
  if (!isFile(configPath)) {
    console.error(`scanbox: config file not found: ${configPath}`);
    console.error(
      "Create one from examples/config.json and place it at that path, or pass --config PATH or set SCANBOX_CONFIG.",
    );
    return 2;
  }
  return runServer(configPath, options);
}
