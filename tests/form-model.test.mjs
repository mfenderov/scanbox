import { test } from "node:test";
import assert from "node:assert/strict";

import {
  FALLBACK_CAPABILITIES,
  FormError,
  buildFormOptions,
  parseScanForm,
} from "../dist/form-model.js";

function caps(overrides = {}) {
  return {
    makeAndModel: "DeskJet 2700 All-in-One Printer series",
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

test("buildFormOptions uses device capabilities", () => {
  const options = buildFormOptions(caps(), {
    default_dpi: 300,
    ocr_languages: "deu+eng",
  });

  assert.deepEqual(
    options.resolution.map((option) => option.value),
    ["75", "100", "200", "300", "600", "1200"],
  );
  assert.equal(options.resolution.at(-1).label, "1200 dpi");
  assert.equal(options.defaultResolution, "300");

  assert.deepEqual(
    options.colorMode.map((option) => option.value),
    ["BlackAndWhite1", "Grayscale8", "RGB24"],
  );
  assert.deepEqual(
    options.colorMode.map((option) => option.label),
    ["Black & white", "Grayscale", "Colour"],
  );
  assert.equal(options.defaultColorMode, "RGB24");

  assert.deepEqual(
    options.inputSource.map((option) => option.value),
    ["Platen"],
  );
  assert.equal(options.inputSource[0].label, "Flatbed");
  assert.equal(options.defaultInputSource, "Platen");

  assert.deepEqual(
    options.intent.map((option) => option.value),
    ["Document", "Photo", "TextAndGraphic", "Preview"],
  );
  assert.deepEqual(
    options.intent.map((option) => option.label),
    ["Document", "Photo", "Text & graphics", "Preview (fast)"],
  );
  assert.equal(options.defaultIntent, "Document");

  assert.deepEqual(
    options.pageSize.map((option) => option.value),
    ["2480x3508", "2550x3300", "1748x2480", "2550x3508"],
  );
  assert.equal(options.defaultPageSize, "2480x3508");
  assert.ok(options.pageSize.map((option) => option.label).includes("A4 (210 × 297 mm)"));
  assert.ok(
    options.pageSize.map((option) => option.label).some((label) => label.startsWith("Maximum")),
  );

  assert.deepEqual(
    options.format.map((option) => option.value),
    ["pdf", "jpg"],
  );
  assert.deepEqual(
    options.format.map((option) => option.label),
    ["PDF", "JPG"],
  );
  assert.equal(options.defaultFormat, "pdf");

  assert.equal(options.ocrLabel, "OCR (German + English)");
  assert.equal(options.capabilitiesNotice, null);
  assert.equal(options.makeAndModel, "DeskJet 2700 All-in-One Printer series");
});

test("default dpi follows config and device list", () => {
  const device = caps({ resolutions: [100, 200, 600] });
  assert.equal(buildFormOptions(device, { default_dpi: 300 }).defaultResolution, "200");
  assert.equal(buildFormOptions(device, { default_dpi: 600 }).defaultResolution, "600");
  assert.equal(buildFormOptions(device, { default_dpi: 50 }).defaultResolution, "100");
});

test("color default falls back to first supported", () => {
  const options = buildFormOptions(caps({ colorModes: ["Grayscale8", "BlackAndWhite1"] }), {
    default_dpi: 300,
  });
  assert.equal(options.defaultColorMode, "Grayscale8");
});

test("sources and intents without preferred defaults", () => {
  const device = caps({ inputSources: ["Feeder"], intents: ["Photo"] });
  const options = buildFormOptions(device, {});
  assert.deepEqual(options.inputSource, [options.inputSource[0]]);
  assert.equal(options.inputSource[0].label, "Document feeder");
  assert.equal(options.defaultInputSource, "Feeder");
  assert.equal(options.defaultIntent, "Photo");
});

test("page sizes are filtered by capabilities", () => {
  const narrow = buildFormOptions(
    caps({ maxWidth: 2480, maxHeight: 3508, minWidth: 8, minHeight: 8 }),
    {},
  );
  assert.deepEqual(
    narrow.pageSize.map((option) => option.value),
    ["2480x3508", "1748x2480"],
  );

  const tiny = buildFormOptions(caps({ maxWidth: 1000, maxHeight: 1000 }), {});
  assert.deepEqual(
    tiny.pageSize.map((option) => option.value),
    ["1000x1000"],
  );
  assert.equal(tiny.pageSize[0].label, "Maximum (85 × 85 mm)");
});

test("unknown modes keep raw labels", () => {
  const options = buildFormOptions(
    caps({ colorModes: ["CMYK"], inputSources: ["Camera"], intents: ["Custom"] }),
    {},
  );
  assert.equal(options.colorMode[0].label, "CMYK");
  assert.equal(options.defaultColorMode, "CMYK");
  assert.equal(options.inputSource[0].label, "Camera");
  assert.equal(options.defaultInputSource, "Camera");
  assert.equal(options.intent[0].label, "Custom");
  assert.equal(options.defaultIntent, "Custom");
});

test("fallback capabilities produce usable options", () => {
  const options = buildFormOptions(FALLBACK_CAPABILITIES, {});
  assert.equal(options.defaultResolution, "300");
  assert.equal(options.defaultPageSize, "2480x3508");
  assert.equal(options.defaultColorMode, "RGB24");
  assert.deepEqual(
    options.format.map((option) => option.value),
    ["pdf", "jpg"],
  );
});

test("notice option and OCR language label", () => {
  const withNotice = buildFormOptions(caps(), {}, { notice: "Using fallback capabilities." });
  assert.equal(withNotice.capabilitiesNotice, "Using fallback capabilities.");

  const custom = buildFormOptions(caps(), { ocr_languages: "deu+xya" });
  assert.equal(custom.ocrLabel, "OCR (German + xya)");

  const empty = buildFormOptions(caps(), { ocr_languages: " + " });
  assert.equal(empty.ocrLabel, "OCR");
});

test("parseScanForm full", () => {
  const form = {
    name: "My Scan",
    folder: "/tmp/target",
    fmt: "jpg",
    dpi: "600",
    color: "Grayscale8",
    input_source: "Platen",
    intent: "TextAndGraphic",
    page_size: "2550x3300",
    ocr: "on",
    combine: "on",
  };
  const seen = [];
  const resolver = (value) => {
    seen.push(value);
    return `${value}/resolved`;
  };

  const request = parseScanForm(form, caps(), {}, resolver);

  assert.deepEqual(seen, ["/tmp/target"]);
  assert.equal(request.name, "My Scan");
  assert.equal(request.folder, "/tmp/target/resolved");
  assert.equal(request.fmt, "jpg");
  assert.equal(request.ocr, true);
  assert.equal(request.combine, true);
  assert.equal(request.resolution, 600);
  assert.deepEqual(request.settings, {
    resolution: 600,
    colorMode: "Grayscale8",
    pageWidth: 2550,
    pageHeight: 3300,
    compression: 25,
    intent: "TextAndGraphic",
    inputSource: "Platen",
  });
});

test("parseScanForm defaults optional fields", () => {
  const form = {
    name: "Minimal",
    folder: "/tmp/target",
    fmt: "pdf",
    dpi: "300",
    color: "RGB24",
  };
  const request = parseScanForm(form, caps(), {}, (value) => value);
  assert.equal(request.fmt, "pdf");
  assert.equal(request.ocr, false);
  assert.equal(request.combine, false);
  assert.equal(request.settings.inputSource, "Platen");
  assert.equal(request.settings.intent, "Document");
  assert.equal(request.settings.pageWidth, 2480);
  assert.equal(request.settings.pageHeight, 3508);
  assert.equal(request.settings.compression, 25);
});

test("parseScanForm applies missing-field defaults", () => {
  const seenFolders = [];
  const request = parseScanForm(
    { name: "Defaults", dpi: "300" },
    caps(),
    {},
    (value) => {
      seenFolders.push(value);
      return "/tmp/default";
    },
  );
  assert.deepEqual(seenFolders, [""]);
  assert.equal(request.fmt, "pdf");
  assert.equal(request.folder, "/tmp/default");
  assert.equal(request.settings.colorMode, "RGB24");
  assert.equal(request.settings.inputSource, "Platen");
  assert.equal(request.settings.intent, "Document");
  assert.equal(request.settings.pageWidth, 2480);
  assert.equal(request.settings.pageHeight, 3508);
});

test("parseScanForm accepts Maximum page size", () => {
  const device = caps({ maxWidth: 1000, maxHeight: 1000 });
  const request = parseScanForm(
    { name: "Tiny", folder: "/tmp", fmt: "pdf", dpi: "300", page_size: "1000x1000" },
    device,
    {},
    (value) => value,
  );
  assert.equal(request.settings.pageWidth, 1000);
  assert.equal(request.settings.pageHeight, 1000);
});

test("parseScanForm rejects invalid values", () => {
  const cases = [
    [{ name: "../evil" }, null, "Name may only contain"],
    [{ name: "" }, null, "Name may only contain"],
    [{ name: "   " }, null, "Name may only contain"],
    [{ name: ".hidden" }, null, "Name may only contain"],
    [{ name: "a".repeat(121) }, null, "Name may only contain"],
    [{ folder: "bad" }, "Pick a valid target folder.", "valid target folder"],
    [{ fmt: "docx" }, null, "Unsupported format"],
    [{ fmt: "pdfa" }, null, "Unsupported format"],
    [{ fmt: "png" }, null, "Unsupported format"],
    [{ dpi: "150" }, null, "Unsupported quality"],
    [{ dpi: "abc" }, null, "Unsupported quality"],
    [{ dpi: "" }, null, "Unsupported quality"],
    [{ color: "CMYK" }, null, "Unsupported colour"],
    [{ input_source: "Feeder" }, null, "Unsupported input source"],
    [{ intent: "Custom" }, null, "Unsupported scan mode"],
    [{ page_size: "100x100" }, null, "Unsupported page size"],
    [{ page_size: "junk" }, null, "Unsupported page size"],
  ];

  for (const [overrides, resolverError, message] of cases) {
    const form = {
      name: "My Scan",
      folder: "/tmp/target",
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
    const resolver = (value) => {
      if (resolverError && value === "bad") {
        throw new Error(resolverError);
      }
      return value;
    };

    assert.throws(
      () => parseScanForm(form, caps(), {}, resolver),
      (error) => {
        assert.ok(error instanceof Error);
        assert.ok(
          error.message.includes(message),
          `expected message to include "${message}", got "${error.message}"`,
        );
        if (resolverError) {
          assert.equal(error.message, resolverError);
          assert.ok(!(error instanceof FormError));
        } else {
          assert.ok(error instanceof FormError);
        }
        return true;
      },
    );
  }
});

test("parseScanForm accepts 120-character name", () => {
  const name = "a".repeat(120);
  const request = parseScanForm(
    { name, folder: "/tmp", fmt: "pdf", dpi: "300" },
    caps(),
    {},
    (value) => value,
  );
  assert.equal(request.name, name);
});
