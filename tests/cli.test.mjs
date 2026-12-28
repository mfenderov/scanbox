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
const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "scanbox-cli-"));
const cacheDir = path.join(tmpRoot, "cache");
const leftoverPids = new Set();

function tempConfig() {
  const file = path.join(tmpRoot, `config-${Date.now()}-${Math.random().toString(16).slice(2)}.json`);
  fs.writeFileSync(
    file,
    JSON.stringify({ scanners: [], folders: [], browse_roots: [tmpRoot] }),
  );
  return file;
}

async function runCli(args) {
  try {
    const result = await execFileAsync(process.execPath, [cli, ...args], {
      env: {
        ...process.env,
        SCANBOX_NO_OPEN: "1",
        XDG_CACHE_HOME: cacheDir,
      },
    });
    return { code: 0, stdout: result.stdout, stderr: result.stderr };
  } catch (error) {
    return {
      code: error.code ?? 1,
      stdout: error.stdout ?? "",
      stderr: error.stderr ?? "",
    };
  }
}

async function freePort() {
  return new Promise((resolve, reject) => {
    const probe = http.createServer();
    probe.once("error", reject);
    probe.listen(0, "127.0.0.1", () => {
      const assigned = probe.address().port;
      probe.close(() => resolve(assigned));
    });
  });
}

async function probeInstance(port) {
  try {
    const response = await fetch(`http://127.0.0.1:${port}/api/instance`, {
      signal: AbortSignal.timeout(1000),
    });
    if (!response.ok) {
      return null;
    }
    return await response.json();
  } catch {
    return null;
  }
}

function isAlive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

async function waitGone(pid) {
  const deadline = Date.now() + 5000;
  while (Date.now() < deadline) {
    if (!isAlive(pid)) {
      return;
    }
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  throw new Error(`pid ${pid} still alive`);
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

test.after(() => {
  for (const pid of leftoverPids) {
    try {
      process.kill(pid, "SIGTERM");
    } catch {
      // Already gone.
    }
  }
  fs.rmSync(tmpRoot, { recursive: true, force: true });
});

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
  const missing = path.join(tmpRoot, `missing-${Date.now()}.json`);
  const result = await runCli(["--config", missing]);
  assert.equal(result.code, 2);
  assert.ok(result.stderr.includes("config file not found"));
});

test("cli starts a detached background server and returns to prompt", async () => {
  const config = tempConfig();
  const port = await freePort();
  const args = [
    "--config",
    config,
    "--host",
    "127.0.0.1",
    "--port",
    String(port),
  ];

  const first = await runCli(args);
  assert.equal(first.code, 0, first.stderr);
  assert.ok(first.stdout.includes(`Scanbox running at http://127.0.0.1:${port}`));
  const firstInstance = await probeInstance(port);
  assert.equal(firstInstance?.name, "Scanbox");
  assert.ok(Number.isInteger(firstInstance.pid));
  leftoverPids.add(firstInstance.pid);
  const page = await fetch(`http://127.0.0.1:${port}/`);
  assert.equal(page.status, 200);
  assert.ok(isAlive(firstInstance.pid));

  const second = await runCli(args);
  assert.equal(second.code, 0, second.stderr);
  assert.ok(second.stdout.includes(`Scanbox running at http://127.0.0.1:${port}`));
  const secondInstance = await probeInstance(port);
  assert.notEqual(secondInstance.pid, firstInstance.pid);
  leftoverPids.add(secondInstance.pid);
  await waitGone(firstInstance.pid);
  assert.ok(isAlive(secondInstance.pid));

  process.kill(secondInstance.pid, "SIGTERM");
  await waitGone(secondInstance.pid);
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
      assert.ok(result.stderr.includes("failed to start server"));
      assert.ok(result.stderr.includes("EADDRINUSE"), result.stderr);
    },
  );
});

test("cli opens an older Scanbox instance without pid instead of restarting", async () => {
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
      assert.ok(result.stdout.includes("already running"));
    },
  );
});
