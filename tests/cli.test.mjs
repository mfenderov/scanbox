import assert from "node:assert/strict";
import { execFile, spawn } from "node:child_process";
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

test("cli restarts a running Scanbox on the same port", async () => {
  const config = tempConfig();
  const port = await new Promise((resolve, reject) => {
    const probe = http.createServer();
    probe.once("error", reject);
    probe.listen(0, "127.0.0.1", () => {
      const assigned = probe.address().port;
      probe.close(() => resolve(assigned));
    });
  });
  const spawnCli = () => {
    const child = spawn(process.execPath, [
      cli,
      "--config",
      config,
      "--host",
      "127.0.0.1",
      "--port",
      String(port),
    ]);
    let stdout = "";
    let stderr = "";
    child.stdout.on("data", (chunk) => {
      stdout += String(chunk);
    });
    child.stderr.on("data", (chunk) => {
      stderr += String(chunk);
    });
    const ready = new Promise((resolveReady, rejectReady) => {
      const timer = setTimeout(
        () => rejectReady(new Error(`timed out: ${stdout} ${stderr}`)),
        8000,
      );
      child.stdout.on("data", () => {
        if (stdout.includes("Scanbox running")) {
          clearTimeout(timer);
          resolveReady();
        }
      });
      child.once("exit", (code) => {
        clearTimeout(timer);
        rejectReady(new Error(`exited early with ${code}: ${stderr}`));
      });
    });
    return { child, ready };
  };
  const waitExit = (child) =>
    new Promise((resolve) => {
      if (child.exitCode !== null) {
        resolve(child.exitCode);
        return;
      }
      child.once("exit", (code) => resolve(code));
    });

  const first = spawnCli();
  let second;
  try {
    await first.ready;
    const firstInstance = await fetch(
      `http://127.0.0.1:${port}/api/instance`,
    ).then((r) => r.json());
    second = spawnCli();
    await second.ready;
    const firstCode = await waitExit(first.child);
    assert.equal(firstCode, 0);
    const secondInstance = await fetch(
      `http://127.0.0.1:${port}/api/instance`,
    ).then((r) => r.json());
    assert.notEqual(secondInstance.pid, firstInstance.pid);
    assert.equal(secondInstance.name, "Scanbox");
  } finally {
    first.child.kill("SIGTERM");
    second?.child.kill("SIGTERM");
  }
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
