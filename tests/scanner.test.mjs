import { test } from "node:test";
import assert from "node:assert/strict";
import http from "node:http";
import net from "node:net";
import { readFile } from "node:fs/promises";
import { XMLParser, XMLValidator } from "fast-xml-parser";

import {
  A4_HEIGHT,
  A4_WIDTH,
  BUSY_RETRY_DELAY,
  BUSY_RETRY_SECONDS,
  EscLScanner,
  ScanError,
} from "../dist/scanner.js";

const SCAN_NS = "http://schemas.hp.com/imaging/escl/2011/05/03";
const PWG_NS = "http://www.pwg.org/schemas/2010/12/sm";
const JPEG_BYTES = Buffer.concat([
  Buffer.from([0xff, 0xd8, 0xff, 0xe0]),
  Buffer.from("fake-jpeg-data"),
  Buffer.from([0xff, 0xd9]),
]);
const JOB_PATH = "/eSCL/ScanJobs/job-1";
const CAPABILITIES_PATH = "/eSCL/ScannerCapabilities";
const HP_CAPS_XML = await readFile(new URL("./fixtures/hp-caps.xml", import.meta.url));

const SYNTHETIC_CAPS_XML = `<?xml version="1.0" encoding="UTF-8"?>
<ScannerCapabilities>
  <MakeAndModel>Generic Scanner</MakeAndModel>
  <Platen>
    <PlatenInputCaps>
      <MinWidth>8</MinWidth>
      <MaxWidth>2550</MaxWidth>
      <MinHeight>8</MinHeight>
      <MaxHeight>3508</MaxHeight>
      <SettingProfiles>
        <SettingProfile>
          <ColorModes>
            <ColorMode>RGB24</ColorMode>
            <ColorMode>Grayscale8</ColorMode>
          </ColorModes>
          <SupportedResolutions>
            <DiscreteResolutions>
              <DiscreteResolution>
                <XResolution>300</XResolution>
                <YResolution>300</YResolution>
              </DiscreteResolution>
              <DiscreteResolution>
                <XResolution>600</XResolution>
                <YResolution>600</YResolution>
              </DiscreteResolution>
            </DiscreteResolutions>
          </SupportedResolutions>
        </SettingProfile>
      </SettingProfiles>
    </PlatenInputCaps>
  </Platen>
  <Adf>
    <AdfSimplexInputCaps>
      <MinWidth>10</MinWidth>
      <MaxWidth>2400</MaxWidth>
      <MinHeight>10</MinHeight>
      <MaxHeight>3000</MaxHeight>
      <SettingProfiles>
        <SettingProfile>
          <ColorModes>
            <ColorMode>Grayscale8</ColorMode>
            <ColorMode>BlackAndWhite1</ColorMode>
          </ColorModes>
          <SupportedResolutions>
            <DiscreteResolutions>
              <DiscreteResolution>
                <XResolution>200</XResolution>
                <YResolution>200</YResolution>
              </DiscreteResolution>
              <DiscreteResolution>
                <XResolution>300</XResolution>
                <YResolution>300</YResolution>
              </DiscreteResolution>
            </DiscreteResolutions>
          </SupportedResolutions>
        </SettingProfile>
      </SettingProfiles>
    </AdfSimplexInputCaps>
    <AdfDuplexInputCaps>
      <MinWidth>50</MinWidth>
      <MaxWidth>2000</MaxWidth>
      <MinHeight>50</MinHeight>
      <MaxHeight>2800</MaxHeight>
      <SettingProfiles>
        <SettingProfile>
          <ColorModes>
            <ColorMode>BlackAndWhite1</ColorMode>
          </ColorModes>
          <SupportedResolutions>
            <DiscreteResolutions>
              <DiscreteResolution>
                <XResolution>150</XResolution>
                <YResolution>150</YResolution>
              </DiscreteResolution>
              <DiscreteResolution>
                <XResolution>400</XResolution>
                <YResolution>600</YResolution>
              </DiscreteResolution>
            </DiscreteResolutions>
          </SupportedResolutions>
        </SettingProfile>
      </SettingProfiles>
    </AdfDuplexInputCaps>
  </Adf>
  <SupportedIntents>
    <Intent>Document</Intent>
    <Intent>Photo</Intent>
  </SupportedIntents>
</ScannerCapabilities>
`;

function handleRequest(req, res, state, port) {
  const send = (status, payload = Buffer.alloc(0), headers = {}) => {
    res.writeHead(status, { "Content-Length": payload.length, ...headers });
    res.end(payload);
  };

  if (req.method === "POST") {
    const status =
      state.postSequence.length > 0 ? state.postSequence.shift() : state.postStatus;
    if (status !== 201) {
      send(status, Buffer.from("error"));
      return;
    }
    const location =
      state.postLocation === undefined
        ? `http://127.0.0.1:${port}${JOB_PATH}`
        : state.postLocation;
    const headers = location === null ? {} : { Location: location };
    send(201, Buffer.alloc(0), headers);
    return;
  }

  if (req.method === "GET") {
    if (req.url === CAPABILITIES_PATH) {
      const payload = Buffer.isBuffer(state.capabilitiesBody)
        ? state.capabilitiesBody
        : Buffer.from(state.capabilitiesBody);
      send(state.capabilitiesStatus, payload, { "Content-Type": "application/xml" });
    } else {
      const payload = Buffer.isBuffer(state.documentBody)
        ? state.documentBody
        : Buffer.from(state.documentBody);
      send(state.documentStatus, payload, { "Content-Type": "image/jpeg" });
    }
    return;
  }

  if (req.method === "DELETE") {
    send(state.deleteStatus, Buffer.alloc(0));
    return;
  }

  send(404, Buffer.from("not found"));
}

async function startFakeServer(overrides = {}) {
  let port = 0;
  const state = {
    postStatus: 201,
    postSequence: [],
    postLocation: undefined,
    documentStatus: 200,
    documentBody: JPEG_BYTES,
    deleteStatus: 200,
    capabilitiesStatus: 200,
    capabilitiesBody: Buffer.alloc(0),
    delayMs: 0,
    requests: [],
    ...overrides,
  };

  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on("data", (chunk) => chunks.push(chunk));
    req.on("end", () => {
      const body = Buffer.concat(chunks);
      state.requests.push({
        method: req.method,
        path: req.url,
        contentType: req.headers["content-type"] ?? null,
        body,
      });
      const respond = () => handleRequest(req, res, state, port);
      if (state.delayMs > 0) {
        const timer = setTimeout(respond, state.delayMs);
        res.on("close", () => clearTimeout(timer));
      } else {
        respond();
      }
    });
  });

  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  port = server.address().port;
  return {
    state,
    baseUrl: `http://127.0.0.1:${port}/eSCL`,
    async close() {
      server.closeAllConnections();
      await new Promise((resolve, reject) => {
        server.close((error) => (error ? reject(error) : resolve()));
      });
    },
  };
}

async function withFakeServer(fn, overrides) {
  const server = await startFakeServer(overrides);
  try {
    await fn(server);
  } finally {
    await server.close();
  }
}

function requestsOf(state, method) {
  return state.requests.filter((request) => request.method === method);
}

function singleRequest(state, method) {
  const matches = requestsOf(state, method);
  assert.equal(matches.length, 1, `expected one ${method} request, got ${matches.length}`);
  return matches[0];
}

async function unusedPort() {
  const server = net.createServer();
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address();
  await new Promise((resolve) => server.close(resolve));
  return port;
}

const SETTINGS_PARSER = new XMLParser({ removeNSPrefix: true, parseTagValue: false });

function parseSettingsXml(body) {
  const xml = Buffer.isBuffer(body) ? body.toString("utf8") : body;
  assert.equal(XMLValidator.validate(xml), true);
  assert.match(
    xml,
    new RegExp(
      `<scan:ScanSettings xmlns:scan="${SCAN_NS.replaceAll("/", "\\/")}" xmlns:pwg="${PWG_NS.replaceAll("/", "\\/")}">`,
    ),
  );
  const parsed = SETTINGS_PARSER.parse(xml);
  assert.ok(parsed.ScanSettings && typeof parsed.ScanSettings === "object");
  return parsed.ScanSettings;
}

async function assertScanError(promise, pattern) {
  await assert.rejects(promise, (error) => {
    assert.ok(error instanceof ScanError, `expected ScanError, got ${error}`);
    if (pattern) assert.match(error.message, pattern);
    return true;
  });
}

async function assertValidationError(promise, pattern) {
  await assert.rejects(promise, (error) => {
    assert.ok(error instanceof Error, `expected Error, got ${error}`);
    assert.ok(!(error instanceof ScanError), `expected validation error, got ScanError`);
    if (pattern) assert.match(error.message, pattern);
    return true;
  });
}

test("exports constants", () => {
  assert.equal(A4_WIDTH, 2480);
  assert.equal(A4_HEIGHT, 3508);
  assert.equal(BUSY_RETRY_SECONDS, 15);
  assert.equal(BUSY_RETRY_DELAY, 0.25);
});

test("POST sends scan settings XML", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    await scanner.scan({
      resolution: 600,
      colorMode: "Grayscale8",
      pageWidth: 1200,
      pageHeight: 1600,
      compression: 40,
    });

    const post = singleRequest(server.state, "POST");
    assert.equal(post.path, "/eSCL/ScanJobs");
    assert.ok(post.contentType.startsWith("text/xml"));

    const root = parseSettingsXml(post.body);
    assert.equal(root.Version, "2.6");
    assert.equal(root.Intent, "Document");
    assert.equal(root.InputSource, "Platen");
    assert.equal(root.ColorMode, "Grayscale8");
    assert.equal(root.XResolution, "600");
    assert.equal(root.YResolution, "600");
    assert.equal(root.DocumentFormat, "image/jpeg");
    assert.equal(root.DocumentFormatExt, "image/jpeg");
    assert.equal(root.CompressionFactor, "40");

    const region = root.ScanRegions?.ScanRegion;
    assert.ok(region && typeof region === "object");
    assert.equal(region.Width, "1200");
    assert.equal(region.Height, "1600");
    assert.equal(region.XOffset, "0");
    assert.equal(region.YOffset, "0");
  });
});

test("custom resolution is accepted and sent", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    await scanner.scan({ resolution: 425 });

    const root = parseSettingsXml(singleRequest(server.state, "POST").body);
    assert.equal(root.XResolution, "425");
    assert.equal(root.YResolution, "425");
  });
});

test("custom intent and input source are sent", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    await scanner.scan({ intent: "Photo", inputSource: "Feeder" });

    const root = parseSettingsXml(singleRequest(server.state, "POST").body);
    assert.equal(root.Intent, "Photo");
    assert.equal(root.InputSource, "Feeder");
  });
});

test("settings values are XML escaped", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    const intent = 'Photo & "Scan" <fast>';
    const colorMode = "RGB<24>&";
    const inputSource = 'Platen & "ADF"';
    await scanner.scan({ intent, colorMode, inputSource });

    const post = singleRequest(server.state, "POST");
    assert.ok(post.body.toString("utf8").includes("&amp;"));
    const root = parseSettingsXml(post.body);
    assert.equal(root.Intent, intent);
    assert.equal(root.ColorMode, colorMode);
    assert.equal(root.InputSource, inputSource);
  });
});

test("default settings use A4, 300 dpi and RGB24", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    await scanner.scan();

    const root = parseSettingsXml(singleRequest(server.state, "POST").body);
    assert.equal(root.ColorMode, "RGB24");
    assert.equal(root.Intent, "Document");
    assert.equal(root.InputSource, "Platen");
    assert.equal(root.XResolution, "300");
    assert.equal(root.YResolution, "300");
    const region = root.ScanRegions.ScanRegion;
    assert.equal(region.Width, String(A4_WIDTH));
    assert.equal(region.Height, String(A4_HEIGHT));
  });
});

test("scan returns fetched document and deletes job", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    const data = await scanner.scan();

    assert.deepEqual(data, JPEG_BYTES);
    assert.equal(singleRequest(server.state, "GET").path, `${JOB_PATH}/NextDocument`);
    assert.equal(singleRequest(server.state, "DELETE").path, JOB_PATH);
    assert.deepEqual(
      server.state.requests.map((request) => request.method),
      ["POST", "GET", "DELETE"],
    );
  });
});

test("base URL with trailing slash works", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(`${server.baseUrl}/`);
    const data = await scanner.scan();

    assert.deepEqual(data, JPEG_BYTES);
    assert.equal(singleRequest(server.state, "POST").path, "/eSCL/ScanJobs");
    assert.equal(singleRequest(server.state, "GET").path, `${JOB_PATH}/NextDocument`);
  });
});

test("Location may be relative or absolute", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    for (const location of [JOB_PATH, "ScanJobs/job-1", "/eSCL/ScanJobs/job-1"]) {
      server.state.postLocation = location;
      server.state.requests.length = 0;

      const data = await scanner.scan();

      assert.deepEqual(data, JPEG_BYTES);
      assert.equal(singleRequest(server.state, "GET").path, `${JOB_PATH}/NextDocument`);
      assert.equal(singleRequest(server.state, "DELETE").path, JOB_PATH);
    }
  });
});

test("DELETE failure is ignored", async () => {
  await withFakeServer(async (server) => {
    server.state.deleteStatus = 500;
    const scanner = new EscLScanner(server.baseUrl);

    const data = await scanner.scan();

    assert.deepEqual(data, JPEG_BYTES);
    assert.equal(requestsOf(server.state, "DELETE").length, 1);
  });
});

test("POST HTTP error raises ScanError", async () => {
  await withFakeServer(async (server) => {
    server.state.postStatus = 500;
    const scanner = new EscLScanner(server.baseUrl);

    await assertScanError(scanner.scan(), /500/);
    assert.deepEqual(requestsOf(server.state, "GET"), []);
    assert.deepEqual(requestsOf(server.state, "DELETE"), []);
  });
});

test("POST unexpected status raises ScanError", async () => {
  await withFakeServer(async (server) => {
    server.state.postStatus = 200;
    const scanner = new EscLScanner(server.baseUrl);

    await assertScanError(scanner.scan(), /201/);
  });
});

test("missing Location raises ScanError", async () => {
  await withFakeServer(async (server) => {
    server.state.postLocation = null;
    const scanner = new EscLScanner(server.baseUrl);

    await assertScanError(scanner.scan(), /Location/);
    assert.deepEqual(requestsOf(server.state, "GET"), []);
    assert.deepEqual(requestsOf(server.state, "DELETE"), []);
  });
});

test("NextDocument HTTP error raises ScanError and deletes job", async () => {
  await withFakeServer(async (server) => {
    server.state.documentStatus = 500;
    const scanner = new EscLScanner(server.baseUrl);

    await assertScanError(scanner.scan(), /500/);
    assert.equal(singleRequest(server.state, "DELETE").path, JOB_PATH);
  });
});

test("connection refused raises ScanError", async () => {
  const port = await unusedPort();
  const scanner = new EscLScanner(`http://127.0.0.1:${port}/eSCL`, { timeoutMs: 5000 });

  await assertScanError(scanner.scan());
});

test("empty text setting raises validation error", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    for (const field of ["colorMode", "intent", "inputSource"]) {
      for (const value of ["", "   "]) {
        await assertValidationError(scanner.scan({ [field]: value }));
      }
    }
    assert.deepEqual(server.state.requests, []);
  });
});

test("non-string text setting raises validation error", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    for (const field of ["colorMode", "intent", "inputSource"]) {
      await assertValidationError(scanner.scan({ [field]: 123 }), /must be a non-empty string/);
    }
    assert.deepEqual(server.state.requests, []);
  });
});

test("invalid resolution raises validation error", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    for (const resolution of [0, -1, true, false, 300.5, "300"]) {
      await assertValidationError(
        scanner.scan({ resolution }),
        /resolution must be a positive integer/,
      );
    }
    assert.deepEqual(server.state.requests, []);
  });
});

test("invalid numeric setting raises validation error", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    for (const field of ["pageWidth", "pageHeight", "compression"]) {
      for (const value of [0, -1, true, "300"]) {
        await assertValidationError(scanner.scan({ [field]: value }));
      }
    }
    assert.deepEqual(server.state.requests, []);
  });
});

test("all device capabilities are accepted", async () => {
  await withFakeServer(async (server) => {
    const scanner = new EscLScanner(server.baseUrl);
    for (const colorMode of ["RGB24", "Grayscale8", "BlackAndWhite1"]) {
      for (const resolution of [75, 100, 200, 300, 600, 1200]) {
        const data = await scanner.scan({ resolution, colorMode });
        assert.deepEqual(data, JPEG_BYTES);
      }
    }
  });
});

test("malformed base URL raises ScanError", async () => {
  const scanner = new EscLScanner("scanner.local/eSCL", { timeoutMs: 5000 });

  await assertScanError(scanner.scan());
});

test("retries POST while scanner is busy", async () => {
  await withFakeServer(async (server) => {
    server.state.postSequence = [503, 503];
    const scanner = new EscLScanner(server.baseUrl, {
      busyRetryMs: 2000,
      busyRetryDelayMs: 5,
    });

    const data = await scanner.scan();

    assert.deepEqual(data, JPEG_BYTES);
    assert.equal(requestsOf(server.state, "POST").length, 3);
  });
});

test("503 until timeout raises ScanError", async () => {
  await withFakeServer(async (server) => {
    server.state.postStatus = 503;
    const scanner = new EscLScanner(server.baseUrl, {
      busyRetryMs: 30,
      busyRetryDelayMs: 10,
    });

    await assertScanError(scanner.scan(), /503/);
    assert.ok(requestsOf(server.state, "POST").length >= 2);
  });
});

test("scan timeout raises ScanError", async () => {
  await withFakeServer(
    async (server) => {
      const scanner = new EscLScanner(server.baseUrl, { timeoutMs: 40 });

      await assertScanError(scanner.scan());
      assert.equal(requestsOf(server.state, "POST").length, 1);
    },
    { delayMs: 200 },
  );
});

test("capabilities parses real HP XML", async () => {
  await withFakeServer(
    async (server) => {
      const scanner = new EscLScanner(server.baseUrl);
      const caps = await scanner.capabilities();

      assert.equal(caps.makeAndModel, "DeskJet 2700 All-in-One Printer series");
      assert.deepEqual(caps.resolutions, [75, 100, 200, 300, 600, 1200]);
      assert.deepEqual(caps.colorModes, ["BlackAndWhite1", "Grayscale8", "RGB24"]);
      assert.deepEqual(caps.inputSources, ["Platen"]);
      assert.deepEqual([...caps.intents].sort(), [
        "Document",
        "Photo",
        "Preview",
        "TextAndGraphic",
      ]);
      assert.deepEqual(caps.contentTypes, ["Photo", "Text", "TextAndPhoto"]);
      assert.deepEqual(caps.documentFormats, [
        "application/octet-stream",
        "image/jpeg",
        "application/pdf",
      ]);
      assert.equal(caps.minWidth, 8);
      assert.equal(caps.maxWidth, 2550);
      assert.equal(caps.minHeight, 8);
      assert.equal(caps.maxHeight, 3508);
      assert.equal(caps.supportsDuplex, false);
      assert.equal(singleRequest(server.state, "GET").path, CAPABILITIES_PATH);
    },
    { capabilitiesBody: HP_CAPS_XML },
  );
});

test("capabilities parses platen and ADF caps", async () => {
  await withFakeServer(
    async (server) => {
      const scanner = new EscLScanner(`${server.baseUrl}/`);
      const caps = await scanner.capabilities();

      assert.equal(caps.makeAndModel, "Generic Scanner");
      assert.deepEqual(caps.resolutions, [150, 200, 300, 600]);
      assert.deepEqual(caps.colorModes, ["RGB24", "Grayscale8", "BlackAndWhite1"]);
      assert.deepEqual(caps.inputSources, ["Platen", "Feeder"]);
      assert.deepEqual(caps.intents, ["Document", "Photo"]);
      assert.equal(caps.minWidth, 8);
      assert.equal(caps.maxWidth, 2550);
      assert.equal(caps.minHeight, 8);
      assert.equal(caps.maxHeight, 3508);
      assert.equal(caps.supportsDuplex, true);
      assert.equal(singleRequest(server.state, "GET").path, CAPABILITIES_PATH);
    },
    { capabilitiesBody: SYNTHETIC_CAPS_XML },
  );
});

test("capabilities HTTP error raises ScanError", async () => {
  await withFakeServer(
    async (server) => {
      server.state.capabilitiesStatus = 500;
      const scanner = new EscLScanner(server.baseUrl);

      await assertScanError(scanner.capabilities(), /500/);
    },
    { capabilitiesBody: HP_CAPS_XML },
  );
});

test("capabilities malformed XML raises ScanError", async () => {
  await withFakeServer(
    async (server) => {
      const scanner = new EscLScanner(server.baseUrl);

      await assertScanError(scanner.capabilities(), /Capabilities parse failed/);
    },
    { capabilitiesBody: Buffer.from("<ScannerCapabilities><broken>") },
  );
});

test("capabilities incomplete without color modes raises ScanError", async () => {
  const incompleteXml = Buffer.from(`<?xml version="1.0"?>
<ScannerCapabilities>
  <MakeAndModel>Incomplete Scanner</MakeAndModel>
  <PlatenInputCaps>
    <SupportedResolutions>
      <DiscreteResolutions>
        <DiscreteResolution>
          <XResolution>300</XResolution>
          <YResolution>300</YResolution>
        </DiscreteResolution>
      </DiscreteResolutions>
    </SupportedResolutions>
  </PlatenInputCaps>
</ScannerCapabilities>
`);
  await withFakeServer(
    async (server) => {
      const scanner = new EscLScanner(server.baseUrl);

      await assertScanError(scanner.capabilities(), /incomplete/);
    },
    { capabilitiesBody: incompleteXml },
  );
});

test("capabilities missing MakeAndModel raises ScanError", async () => {
  const incompleteXml = Buffer.from(`<?xml version="1.0"?>
<ScannerCapabilities>
  <PlatenInputCaps>
    <SettingProfile>
      <ColorModes><ColorMode>RGB24</ColorMode></ColorModes>
      <SupportedResolutions>
        <DiscreteResolutions>
          <DiscreteResolution>
            <XResolution>300</XResolution>
            <YResolution>300</YResolution>
          </DiscreteResolution>
        </DiscreteResolutions>
      </SupportedResolutions>
    </SettingProfile>
  </PlatenInputCaps>
</ScannerCapabilities>
`);
  await withFakeServer(
    async (server) => {
      const scanner = new EscLScanner(server.baseUrl);

      await assertScanError(scanner.capabilities(), /incomplete/);
    },
    { capabilitiesBody: incompleteXml },
  );
});

test("capabilities connection refused raises ScanError", async () => {
  const port = await unusedPort();
  const scanner = new EscLScanner(`http://127.0.0.1:${port}/eSCL`, { timeoutMs: 5000 });

  await assertScanError(scanner.capabilities());
});
