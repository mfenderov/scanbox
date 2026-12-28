import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";

import { createServer } from "../dist/app.js";
import { PipelineError } from "../dist/pipeline.js";
import { ScanError } from "../dist/scanner.js";

const FIRST_SCANNER = "http://scanner.test/eSCL";
const SECOND_SCANNER = "http://canon.test/eSCL";

function makeCapabilities(overrides = {}) {
  return {
    makeAndModel: "Fake DeskJet 2700",
    resolutions: [75, 100, 200, 300, 600, 1200],
    colorModes: ["BlackAndWhite1", "Grayscale8", "RGB24"],
    inputSources: ["Platen"],
    intents: ["Document", "Photo", "TextAndGraphic", "Preview"],
    contentTypes: ["Photo", "Text", "TextAndPhoto"],
    documentFormats: ["image/jpeg", "application/pdf"],
    minWidth: 8,
    maxWidth: 2550,
    minHeight: 8,
    maxHeight: 3508,
    supportsDuplex: false,
    ...overrides,
  };
}

class FakeScanner {
  constructor(capabilities) {
    this.calls = [];
    this.capabilityCalls = 0;
    this.result = Buffer.from("fake-jpeg-data");
    this.error = null;
    this.capabilitiesError = null;
    this._capabilities = capabilities ?? makeCapabilities();
  }

  async scan(settings) {
    this.calls.push(settings);
    if (this.error) {
      throw this.error;
    }
    return this.result;
  }

  async capabilities() {
    this.capabilityCalls += 1;
    if (this.capabilitiesError) {
      throw this.capabilitiesError;
    }
    return this._capabilities;
  }
}

class Client {
  constructor(baseUrl) {
    this.baseUrl = baseUrl;
    this.cookie = "";
  }

  async request(method, pathname, form) {
    const headers = {};
    let body;
    if (form !== undefined) {
      headers["Content-Type"] = "application/x-www-form-urlencoded";
      body = new URLSearchParams(form).toString();
    }
    if (this.cookie) {
      headers.Cookie = this.cookie;
    }
    const response = await fetch(this.baseUrl + pathname, {
      method,
      headers,
      body,
      redirect: "manual",
    });
    const setCookie = response.headers.get("set-cookie");
    if (setCookie) {
      this.cookie = setCookie.split(";")[0];
    }
    const buffer = Buffer.from(await response.arrayBuffer());
    return {
      status: response.status,
      contentType: response.headers.get("content-type") ?? "",
      headers: response.headers,
      body: buffer.toString("utf8"),
      buffer,
    };
  }

  openForm() {
    return this.request("GET", "/");
  }

  raw(method, pathname) {
    return this.request(method, pathname);
  }
}

function rawHttpGet(env, rawPath) {
  return new Promise((resolve, reject) => {
    const req = http.request(
      { host: "127.0.0.1", port: env.port, path: rawPath, method: "GET" },
      (res) => {
        res.resume();
        res.on("end", () => resolve(res.statusCode));
      },
    );
    req.on("error", reject);
    req.end();
  });
}

async function makeEnv() {
  const tmp = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "scanbox-app-")));
  const folder = path.join(tmp, "scans");
  fs.mkdirSync(folder);
  const config = {
    ocr_languages: "deu+eng",
    default_dpi: 300,
    browse_roots: [tmp],
    scanners: [
      { label: "Fake HP", url: FIRST_SCANNER },
      { label: "Fake Canon", url: SECOND_SCANNER },
    ],
    folders: [
      { label: "Windows Scans", path: folder },
      { label: "Documents", path: tmp },
    ],
  };
  const scanners = {
    [FIRST_SCANNER]: new FakeScanner(),
    [SECOND_SCANNER]: new FakeScanner(),
  };
  const state = {
    tmp,
    folder,
    scanners,
    scanner: scanners[FIRST_SCANNER],
    urls: [],
    saved: [],
    failNext: false,
  };

  const scannerFactory = (url) => {
    state.urls.push(url);
    const scanner = scanners[url];
    if (!scanner) {
      throw new Error(`unexpected scanner url: ${url}`);
    }
    return scanner;
  };

  const fakeSavePages = async (pages, options) => {
    if (state.failNext) {
      state.failNext = false;
      throw new PipelineError("OCR failed");
    }
    state.saved.push({ pages: [...pages], options: { ...options } });
    const extension = options.fmt === "jpg" ? "jpg" : "pdf";
    let output = path.join(options.folder, `${options.stem}.${extension}`);
    if (!options.overwrite) {
      let counter = 1;
      const baseStem = options.stem;
      while (fs.existsSync(output)) {
        output = path.join(options.folder, `${baseStem}-${counter}.${extension}`);
        counter += 1;
      }
    }
    fs.writeFileSync(output, `output-${pages.length}`);
    return [output];
  };

  const server = createServer(config, {
    scannerFactory,
    savePagesFn: fakeSavePages,
    sessionRoot: path.join(tmp, "sessions"),
  });
  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });
  state.port = server.address().port;
  state.baseUrl = `http://127.0.0.1:${state.port}`;
  state.client = () => new Client(state.baseUrl);
  state.close = () => new Promise((resolve) => server.close(resolve));
  return state;
}

function selectOptions(html, name) {
  for (const match of html.matchAll(/<select\b[^>]*>[\s\S]*?<\/select>/g)) {
    const tag = match[0];
    if (!new RegExp(`name="${name}"`).test(tag)) {
      continue;
    }
    const options = [];
    for (const optionMatch of tag.matchAll(/<option\b[^>]*>/g)) {
      const optionTag = optionMatch[0];
      const valueMatch = optionTag.match(/value="([^"]*)"/);
      options.push({
        value: valueMatch ? valueMatch[1] : "",
        selected: /\bselected\b/.test(optionTag),
      });
    }
    return options;
  }
  throw new Error(`select ${name} not found`);
}

function selectValues(html, name) {
  return selectOptions(html, name).map((option) => option.value);
}

function selectedValue(html, name) {
  const selected = selectOptions(html, name).filter((option) => option.selected);
  assert.equal(selected.length, 1, `select ${name} selected=${JSON.stringify(selected)}`);
  return selected[0].value;
}

function unescapeHtml(text) {
  return text
    .replaceAll("&amp;", "&")
    .replaceAll("&lt;", "<")
    .replaceAll("&gt;", ">")
    .replaceAll("&quot;", '"')
    .replaceAll("&#34;", '"')
    .replaceAll("&#39;", "'");
}

function scanForm(folder, overrides = {}) {
  return {
    scanner: FIRST_SCANNER,
    name: "My Scan",
    folder: String(folder),
    fmt: "pdf",
    dpi: "300",
    color: "RGB24",
    input_source: "Platen",
    intent: "Document",
    page_size: "2480x3508",
    ocr: "on",
    combine: "on",
    ...overrides,
  };
}

function scan(env, client, overrides = {}) {
  const folder = overrides.folder ?? env.folder;
  return client.request("POST", "/scan", scanForm(folder, overrides));
}

test("index renders instantly without waiting for printer capabilities", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  const { status, contentType, body } = await client.openForm();
  assert.equal(status, 200);
  assert.ok(contentType.startsWith("text/html"));
  const text = unescapeHtml(body);
  for (const expected of [
    "Scanbox",
    'id="scanform"',
    'name="scanner"',
    "Fake HP",
    "Fake Canon",
    'name="name"',
    "Scan_",
    `name="folder" value="${env.folder}"`,
    `id="folder-display">${env.folder}<`,
    'id="folder-dialog"',
    'hx-get="/browse"',
    'hx-post="/scan"',
    'hx-target="#result"',
    "Scan page",
    "Combine into single document",
    "OCR (German + English)",
    "Black & white",
    "Grayscale",
    "Colour",
    "Flatbed",
    "A4 (210 × 297 mm)",
    "PDF",
    "JPG",
    'rel="manifest" href="/manifest.webmanifest"',
    "serviceWorker.register('/sw.js')",
    'hx-get="/options?scanner=http%3A%2F%2Fscanner.test%2FeSCL"',
    'hx-trigger="load"',
    'hx-swap="outerHTML"',
  ]) {
    assert.ok(text.includes(expected), `missing: ${expected}`);
  }
  for (const absent of ["Save PDF", "Pages (", "Add existing PDF", "PDF/A", "PNG"]) {
    assert.ok(!text.includes(absent), `unexpected: ${absent}`);
  }
  assert.equal(env.scanner.capabilityCalls, 0);
  assert.equal(selectedValue(body, "scanner"), FIRST_SCANNER);
  assert.deepEqual(selectValues(body, "dpi"), ["100", "200", "300", "600"]);
  assert.equal(selectedValue(body, "dpi"), "300");
  assert.deepEqual(selectValues(body, "color"), ["RGB24", "Grayscale8", "BlackAndWhite1"]);
  assert.equal(selectedValue(body, "color"), "RGB24");
  assert.deepEqual(selectValues(body, "input_source"), ["Platen"]);
  assert.equal(selectedValue(body, "input_source"), "Platen");
  assert.deepEqual(selectValues(body, "intent"), ["Document", "Photo", "TextAndGraphic"]);
  assert.equal(selectedValue(body, "intent"), "Document");
  assert.deepEqual(selectValues(body, "page_size"), ["2480x3508", "1748x2480"]);
  assert.equal(selectedValue(body, "page_size"), "2480x3508");
  assert.deepEqual(selectValues(body, "fmt"), ["pdf", "jpg"]);
  assert.equal(selectedValue(body, "fmt"), "pdf");
  assert.ok(client.cookie.startsWith("scanbox_sid="));

  const query = new URLSearchParams({ scanner: FIRST_SCANNER }).toString();
  const options = await client.request("GET", `/options?${query}`);
  assert.equal(options.status, 200);
  assert.equal(env.scanner.capabilityCalls, 1);
  assert.ok(!options.body.includes('hx-trigger="load"'));
  const optionsText = unescapeHtml(options.body);
  for (const expected of [
    "1200 dpi",
    "Preview (fast)",
    "Text & graphics",
    "A4 (210 × 297 mm)",
    "Letter (216 × 279 mm)",
    "Maximum",
  ]) {
    assert.ok(optionsText.includes(expected), `missing: ${expected}`);
  }
  assert.deepEqual(selectValues(options.body, "dpi"), ["75", "100", "200", "300", "600", "1200"]);
  assert.equal(selectedValue(options.body, "dpi"), "300");
  assert.deepEqual(selectValues(options.body, "color"), ["BlackAndWhite1", "Grayscale8", "RGB24"]);
  assert.deepEqual(selectValues(options.body, "intent"), ["Document", "Photo", "TextAndGraphic", "Preview"]);
  assert.deepEqual(selectValues(options.body, "page_size"), [
    "2480x3508",
    "2550x3300",
    "1748x2480",
    "2550x3508",
  ]);

  const cached = await client.openForm();
  assert.ok(unescapeHtml(cached.body).includes("1200 dpi"));
  assert.ok(!cached.body.includes('hx-trigger="load"'));
  assert.equal(env.scanner.capabilityCalls, 1);
});

test("options fragment for other scanner uses its capabilities", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  env.scanners[SECOND_SCANNER]._capabilities = makeCapabilities({
    makeAndModel: "Canon Test",
    resolutions: [200, 400],
    colorModes: ["Grayscale8"],
    inputSources: ["Platen", "Feeder"],
    intents: ["Document"],
    minWidth: 8,
    maxWidth: 2480,
    minHeight: 8,
    maxHeight: 3508,
  });
  const client = env.client();
  await client.openForm();
  const query = new URLSearchParams({ scanner: SECOND_SCANNER }).toString();
  const { status, contentType, body } = await client.request("GET", `/options?${query}`);
  assert.equal(status, 200);
  assert.ok(contentType.startsWith("text/html"));
  assert.ok(body.includes('id="scan-options"'));
  assert.deepEqual(selectValues(body, "dpi"), ["200", "400"]);
  assert.equal(selectedValue(body, "dpi"), "200");
  assert.deepEqual(selectValues(body, "color"), ["Grayscale8"]);
  assert.deepEqual(selectValues(body, "input_source"), ["Platen", "Feeder"]);
  assert.deepEqual(selectValues(body, "intent"), ["Document"]);
  assert.ok(unescapeHtml(body).includes("Document feeder"));
  assert.ok(!body.includes("1200 dpi"));

  const unknown = new URLSearchParams({ scanner: "http://unknown.test/eSCL" }).toString();
  const fallback = await client.request("GET", `/options?${unknown}`);
  assert.deepEqual(selectValues(fallback.body, "dpi"), ["75", "100", "200", "300", "600", "1200"]);
});

test("capabilities fallback notice is served by the options endpoint", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  env.scanner.capabilitiesError = new ScanError("Printer unreachable");
  const client = env.client();
  const { status, body } = await client.openForm();
  assert.equal(status, 200);
  assert.equal(env.scanner.capabilityCalls, 0);
  assert.ok(body.includes('hx-trigger="load"'));
  assert.ok(!unescapeHtml(body).includes("Could not read printer capabilities"));

  const query = new URLSearchParams({ scanner: FIRST_SCANNER }).toString();
  const options = await client.request("GET", `/options?${query}`);
  assert.equal(options.status, 200);
  assert.equal(env.scanner.capabilityCalls, 1);
  const text = unescapeHtml(options.body);
  assert.ok(text.includes("Could not read printer capabilities"));
  assert.ok(text.includes("Printer unreachable"));
  assert.deepEqual(selectValues(options.body, "dpi"), ["100", "200", "300", "600"]);
  assert.equal(selectedValue(options.body, "dpi"), "300");
});

test("scan saves automatically and shows open link", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  const { status, body } = await scan(env, client);
  assert.equal(status, 200);
  assert.ok(body.includes("Page 1 saved"));
  assert.ok(body.includes("Open scanned document"));
  assert.ok(body.includes('href="/document"'));
  assert.equal(env.scanner.calls.length, 1);
  const settings = env.scanner.calls[0];
  assert.equal(settings.resolution, 300);
  assert.equal(settings.colorMode, "RGB24");
  assert.equal(settings.inputSource, "Platen");
  assert.equal(settings.intent, "Document");
  assert.equal(settings.pageWidth, 2480);
  assert.equal(settings.pageHeight, 3508);
  assert.equal(env.saved.length, 1);
  const { pages, options } = env.saved[0];
  assert.equal(pages.length, 1);
  assert.equal(options.stem, "My Scan");
  assert.equal(options.folder, env.folder);
  assert.equal(options.fmt, "pdf");
  assert.equal(options.ocr, true);
  assert.equal(options.ocrLanguages, "deu+eng");
  assert.equal(options.dpi, 300);
  assert.equal(options.combine, true);
  assert.equal(options.overwrite, false);
});

test("second scan appends to same document", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  await scan(env, client);
  let result = await scan(env, client);
  assert.equal(result.status, 200);
  assert.ok(result.body.includes("Page 2 added"));
  assert.ok(result.body.includes("Open scanned document"));
  assert.equal(env.saved.length, 2);
  assert.equal(env.saved[1].pages.length, 2);
  assert.equal(env.saved[1].options.overwrite, true);
  assert.equal(env.saved[1].options.stem, "My Scan");
  assert.equal(env.saved[1].options.folder, env.folder);
  assert.equal(fs.readFileSync(path.join(env.folder, "My Scan.pdf"), "utf8"), "output-2");

  result = await scan(env, client);
  assert.ok(result.body.includes("Page 3 added"));
  assert.equal(fs.readFileSync(path.join(env.folder, "My Scan.pdf"), "utf8"), "output-3");
});

test("colliding name keeps one document", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const existing = path.join(env.folder, "My Scan.pdf");
  fs.writeFileSync(existing, "existing");
  const client = env.client();
  await client.openForm();
  let result = await scan(env, client);
  assert.ok(result.body.includes("My Scan-1.pdf"));
  assert.ok(result.body.includes("Page 1 saved"));
  assert.equal(env.saved[0].options.stem, "My Scan");
  assert.equal(env.saved[0].options.overwrite, false);

  result = await scan(env, client);
  assert.ok(result.body.includes("Page 2 added"));
  assert.equal(env.saved[1].options.stem, "My Scan-1");
  assert.equal(env.saved[1].options.overwrite, true);
  assert.equal(fs.readFileSync(existing, "utf8"), "existing");
  assert.equal(fs.readFileSync(path.join(env.folder, "My Scan-1.pdf"), "utf8"), "output-2");
});

test("uncombined scan saves separate documents", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  const form = scanForm(env.folder);
  delete form.combine;
  let result = await client.request("POST", "/scan", form);
  assert.ok(result.body.includes("Page 1 saved"));
  result = await client.request("POST", "/scan", form);
  assert.ok(result.body.includes("Page 1 saved"));
  assert.ok(result.body.includes("My Scan-1.pdf"));
  assert.equal(env.saved.length, 2);
  for (const entry of env.saved) {
    assert.equal(entry.pages.length, 1);
    assert.equal(entry.options.combine, false);
    assert.equal(entry.options.overwrite, false);
  }
});

test("change name starts new document", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  await scan(env, client, { name: "First" });
  const result = await scan(env, client, { name: "Second" });
  assert.ok(result.body.includes("Page 1 saved"));
  assert.ok(result.body.includes("Second.pdf"));
  assert.equal(env.saved.length, 2);
  assert.equal(env.saved[1].options.overwrite, false);
  assert.equal(env.saved[1].pages.length, 1);
  assert.ok(fs.existsSync(path.join(env.folder, "First.pdf")));
});

test("select printer uses that scanner and starts new document", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const canon = env.scanners[SECOND_SCANNER];
  const client = env.client();
  await client.openForm();
  await scan(env, client);
  const result = await scan(env, client, { scanner: SECOND_SCANNER });
  assert.ok(result.body.includes("Page 1 saved"));
  assert.ok(result.body.includes("My Scan-1.pdf"));
  assert.equal(env.scanner.calls.length, 1);
  assert.equal(canon.calls.length, 1);
  assert.equal(env.saved[1].options.overwrite, false);
  assert.equal(env.saved[1].pages.length, 1);
});

test("custom scan settings are passed to scanner", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const canon = env.scanners[SECOND_SCANNER];
  canon._capabilities = makeCapabilities({
    resolutions: [200, 400],
    colorModes: ["Grayscale8"],
    inputSources: ["Platen", "Feeder"],
    intents: ["Document"],
    minWidth: 8,
    maxWidth: 2480,
    minHeight: 8,
    maxHeight: 3508,
  });
  const client = env.client();
  await client.openForm();
  const result = await scan(env, client, {
    scanner: SECOND_SCANNER,
    dpi: "400",
    color: "Grayscale8",
    input_source: "Feeder",
    intent: "Document",
    page_size: "2480x3508",
  });
  assert.equal(result.status, 200);
  assert.ok(result.body.includes("Page 1 saved"));
  const settings = canon.calls[0];
  assert.equal(settings.resolution, 400);
  assert.equal(settings.colorMode, "Grayscale8");
  assert.equal(settings.inputSource, "Feeder");
  assert.equal(settings.intent, "Document");
  assert.equal(settings.pageWidth, 2480);
  assert.equal(settings.pageHeight, 3508);
});

test("scan defaults optional fields", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  const form = scanForm(env.folder);
  delete form.input_source;
  delete form.intent;
  delete form.page_size;
  const result = await client.request("POST", "/scan", form);
  assert.equal(result.status, 200);
  assert.ok(result.body.includes("Page 1 saved"));
  const settings = env.scanner.calls[0];
  assert.equal(settings.inputSource, "Platen");
  assert.equal(settings.intent, "Document");
  assert.equal(settings.pageWidth, 2480);
  assert.equal(settings.pageHeight, 3508);
});

test("scan error does not add page", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  await scan(env, client);
  env.scanner.error = new ScanError("Scanner offline");
  let result = await scan(env, client);
  assert.equal(result.status, 200);
  assert.ok(result.body.includes('role="alert"'));
  assert.ok(result.body.includes("Scanner offline"));
  assert.equal(env.saved.length, 1);

  env.scanner.error = null;
  result = await scan(env, client);
  assert.ok(result.body.includes("Page 2 added"));
  assert.equal(env.saved[1].pages.length, 2);
});

test("save failure keeps previous document", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  await scan(env, client);
  assert.equal(fs.readFileSync(path.join(env.folder, "My Scan.pdf"), "utf8"), "output-1");

  env.failNext = true;
  let result = await scan(env, client);
  assert.ok(result.body.includes('role="alert"'));
  assert.ok(result.body.includes("OCR failed"));
  assert.equal(fs.readFileSync(path.join(env.folder, "My Scan.pdf"), "utf8"), "output-1");

  result = await scan(env, client);
  assert.ok(result.body.includes("Page 2 added"));
  assert.equal(fs.readFileSync(path.join(env.folder, "My Scan.pdf"), "utf8"), "output-2");
});

test("document endpoint serves latest output", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  let response = await client.raw("GET", "/document");
  assert.equal(response.status, 404);
  await client.openForm();
  await scan(env, client);
  response = await client.raw("GET", "/document");
  assert.equal(response.status, 200);
  assert.equal(response.contentType, "application/pdf");
  assert.ok((response.headers.get("content-disposition") ?? "").startsWith("inline;"));
  assert.deepEqual(response.buffer, fs.readFileSync(path.join(env.folder, "My Scan.pdf")));

  const other = env.client();
  response = await other.raw("GET", "/document");
  assert.equal(response.status, 404);
});

const invalidCases = [
  [{ name: "../evil" }, "Name may only contain"],
  [{ name: "" }, "Name may only contain"],
  [{ folder: "/not/configured" }, "valid target folder"],
  [{ fmt: "docx" }, "Unsupported format"],
  [{ dpi: "150" }, "Unsupported quality"],
  [{ scanner: "http://evil.test/eSCL" }, "valid printer"],
  [{ color: "CMYK" }, "Unsupported colour"],
  [{ input_source: "Feeder" }, "Unsupported input source"],
  [{ intent: "Custom" }, "Unsupported scan mode"],
  [{ page_size: "100x100" }, "Unsupported page size"],
];

for (const [overrides, message] of invalidCases) {
  test(`scan rejects invalid input: ${JSON.stringify(overrides)}`, async (t) => {
    const env = await makeEnv();
    t.after(() => env.close());
    const client = env.client();
    await client.openForm();
    const result = await scan(env, client, overrides);
    assert.equal(result.status, 200);
    assert.ok(result.body.includes('role="alert"'));
    assert.ok(result.body.includes(message), `expected ${message} in ${result.body}`);
    assert.equal(env.saved.length, 0);
    assert.equal(env.scanner.calls.length, 0);
  });
}

test("scan accepts custom browsed folder", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const custom = path.join(env.folder, "New Target");
  fs.mkdirSync(custom);
  const client = env.client();
  await client.openForm();
  const result = await scan(env, client, { folder: custom });
  assert.equal(result.status, 200);
  assert.ok(result.body.includes("Open scanned document"));
  assert.equal(env.saved[0].options.folder, custom);
  assert.ok(fs.existsSync(path.join(custom, "My Scan.pdf")));
});

test("browse lists subfolders and navigates", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const subA = path.join(env.folder, "Sub A");
  const subB = path.join(env.folder, "Sub B");
  fs.mkdirSync(subA);
  fs.mkdirSync(subB);
  fs.writeFileSync(path.join(env.folder, "file.pdf"), "%PDF");
  const client = env.client();
  await client.openForm();

  let query = new URLSearchParams({ path: env.folder }).toString();
  let response = await client.request("GET", `/browse?${query}`);
  assert.equal(response.status, 200);
  assert.ok(response.contentType.startsWith("text/html"));
  assert.ok(response.body.includes("Sub A/"));
  assert.ok(response.body.includes("Sub B/"));
  assert.ok(!response.body.includes("file.pdf"));
  assert.ok(response.body.includes(`data-path="${env.folder}"`));
  assert.ok(response.body.includes("Select this folder"));
  assert.ok(response.body.includes("Windows Scans"));
  assert.ok(response.body.includes(">Up<"));

  query = new URLSearchParams({ path: subA }).toString();
  response = await client.request("GET", `/browse?${query}`);
  assert.ok(response.body.includes("No subfolders."));
  assert.ok(response.body.includes(`data-path="${subA}"`));

  query = new URLSearchParams({ folder: subB }).toString();
  response = await client.request("GET", `/browse?${query}`);
  assert.ok(response.body.includes(`data-path="${subB}"`));
});

test("browse rejects outside folder and root has no up", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  await client.openForm();
  let query = new URLSearchParams({ path: "/etc" }).toString();
  let response = await client.request("GET", `/browse?${query}`);
  assert.ok(response.body.includes(`data-path="${env.folder}"`));
  assert.ok(!response.body.includes('data-path="/etc"'));

  query = new URLSearchParams({ path: env.tmp }).toString();
  response = await client.request("GET", `/browse?${query}`);
  assert.ok(response.body.includes('data-path="'));
  assert.ok(!response.body.includes(">Up<"));
});

test("PWA manifest icons and service worker served", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  let response = await client.raw("GET", "/manifest.webmanifest");
  assert.equal(response.status, 200);
  assert.ok(response.contentType.startsWith("application/manifest+json"));
  const manifest = JSON.parse(response.body);
  assert.equal(manifest.short_name, "Scanbox");
  assert.equal(manifest.display, "standalone");
  assert.equal(manifest.start_url, "/");
  const sizes = new Set(manifest.icons.map((icon) => icon.sizes));
  assert.ok(sizes.has("192x192"));
  assert.ok(sizes.has("512x512"));
  for (const icon of manifest.icons) {
    const iconResponse = await client.raw("GET", icon.src);
    assert.equal(iconResponse.status, 200);
    assert.equal(iconResponse.contentType, "image/png");
    assert.deepEqual(
      iconResponse.buffer.subarray(0, 8),
      Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    );
  }

  response = await client.raw("GET", "/sw.js");
  assert.equal(response.status, 200);
  assert.ok(response.contentType.includes("javascript"));
  assert.ok(response.body.includes("fetch"));
});

test("static files served and traversal blocked", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  let response = await client.raw("GET", "/static/pico.min.css");
  assert.equal(response.status, 200);
  assert.ok(response.contentType.startsWith("text/css"));
  assert.ok(response.buffer.length > 1000);

  response = await client.raw("GET", "/static/htmx.min.js");
  assert.equal(response.status, 200);
  assert.ok(response.contentType.includes("javascript"));

  const status = await rawHttpGet(env, "/static/../app.py");
  assert.equal(status, 404);
});

test("instance endpoint returns name and pid", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  const response = await client.raw("GET", "/api/instance");
  assert.equal(response.status, 200);
  assert.ok(response.contentType.startsWith("application/json"));
  const data = JSON.parse(response.body);
  assert.equal(data.name, "Scanbox");
  assert.equal(data.pid, process.pid);
});

test("unknown paths return 404", async (t) => {
  const env = await makeEnv();
  t.after(() => env.close());
  const client = env.client();
  assert.equal((await client.request("GET", "/nope")).status, 404);
  assert.equal((await client.request("POST", "/nope")).status, 404);
  assert.equal((await client.request("POST", "/save", scanForm(env.folder))).status, 404);
});
