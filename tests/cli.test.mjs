import assert from "node:assert/strict";
import { execFile } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);
const repoRoot = path.resolve(import.meta.dirname, "..");
const cli = path.join(repoRoot, "bin", "scanbox.js");

function tempConfig() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "scanbox-cli-"));
  const file = path.join(dir, "config.json");
  fs.writeFileSync(
    file,
    JSON.stringify({ scanners: [], folders: [], browse_roots: [dir] }),
  );
  return file;
}

async function runCli(args) {
  try {
    const result = await execFileAsync(process.execPath, [cli, ...args]);
    return { code: 0, stdout: result.stdout, stderr: result.stderr };
  } catch (error) {
    return {
      code: error.code ?? 1,
      stdout: error.stdout ?? "",
      stderr: error.stderr ?? "",
    };
  }
}

async function withServer(handler, fn) {
  const server = http.createServer(handler);
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  try {
    await fn(server.address().port);
  } finally {
    await new Promise((resolve) => server.close(resolve));
  }
}

test("cli prints version", async () => {
  const result = await runCli(["--version"]);
  assert.equal(result.code, 0);
  assert.match(result.stdout.trim(), /^scanbox \d+\.\d+\.\d+$/);
});

test("cli prints help", async () => {
  const result = await runCli(["--help"]);
  assert.equal(result.code, 0);
  assert.ok(result.stdout.includes("--config PATH"));
});

test("cli reports missing config", async () => {
  const missing = path.join(os.tmpdir(), `scanbox-missing-${Date.now()}.json`);
  const result = await runCli(["--config", missing]);
  assert.equal(result.code, 2);
  assert.ok(result.stderr.includes("config file not found"));
});

test("cli treats port held by another Scanbox as already running", async () => {
  await withServer(
    (req, res) => {
      if (req.url === "/manifest.webmanifest") {
        res.writeHead(200, { "Content-Type": "application/manifest+json" });
        res.end(JSON.stringify({ name: "Scanbox" }));
        return;
      }
      res.writeHead(404);
      res.end();
    },
    async (port) => {
      const result = await runCli([
        "--config",
        tempConfig(),
        "--host",
        "127.0.0.1",
        "--port",
        String(port),
      ]);
      assert.equal(result.code, 0);
      assert.ok(result.stdout.includes("Scanbox is already running"));
    },
  );
});

test("cli reports EADDRINUSE when port belongs to another service", async () => {
  await withServer(
    (req, res) => {
      res.writeHead(404);
      res.end("other app");
    },
    async (port) => {
      const result = await runCli([
        "--config",
        tempConfig(),
        "--host",
        "127.0.0.1",
        "--port",
        String(port),
      ]);
      assert.equal(result.code, 1);
      assert.ok(result.stderr.includes("EADDRINUSE"));
    },
  );
});
