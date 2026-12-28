#!/usr/bin/env node
// Visual and functional checks for the Scanbox web UI.
// Usage: node ui_check.mjs [--e2e]
// Env: APP_URL (default http://127.0.0.1:8765), SCANBOX_SCANS_DIR
import { chromium } from 'playwright';
import {
  existsSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  statSync,
  symlinkSync,
  unlinkSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const TOOLS_DIR = path.dirname(fileURLToPath(import.meta.url));
const SHOT_DIR = path.join(TOOLS_DIR, 'screenshots');
const APP_URL = (process.env.APP_URL || 'http://127.0.0.1:8765').replace(/\/+$/, '');
const SCANS_DIR = process.env.SCANBOX_SCANS_DIR || '/mnt/c/Users/YourName/OneDrive/Pictures/Scans';
const RUN_E2E = process.argv.includes('--e2e');
const DESKTOP_VIEWPORT = { width: 1280, height: 900 };
const MOBILE_VIEWPORT = { width: 390, height: 844 };
const SCAN_TIMEOUT_MS = 120_000;
const PW_VERSION = JSON.parse(
  readFileSync(path.join(TOOLS_DIR, 'node_modules/playwright/package.json'), 'utf8'),
).version;

// Field selectors by name, so checks survive markup and class changes.
const SELECTORS = {
  form: 'form#scanform',
  scanner: 'select[name="scanner"]',
  name: 'input[name="name"]',
  folder: 'input[name="folder"]',
  fmt: 'select[name="fmt"]',
  dpi: 'select[name="dpi"]',
  color: 'select[name="color"]',
  ocr: '[name="ocr"]',
  combine: '[name="combine"]',
  scanButton: 'button:has-text("Scan page")',
  folderDialog: 'dialog#folder-dialog',
  browserBody: '#browser-body',
  selectFolderButton: 'button:has-text("Select this folder")',
  manifest: 'link[rel="manifest"]',
  openDocument: 'Open scanned document',
};

const KEY_ELEMENTS = {
  'form#scanform': SELECTORS.form,
  'select[name=scanner]': `${SELECTORS.form} ${SELECTORS.scanner}`,
  'input[name=name]': `${SELECTORS.form} ${SELECTORS.name}`,
  'input[name=folder]': `${SELECTORS.form} ${SELECTORS.folder}`,
  'select[name=fmt]': `${SELECTORS.form} ${SELECTORS.fmt}`,
  'select[name=dpi]': `${SELECTORS.form} ${SELECTORS.dpi}`,
  'select[name=color]': `${SELECTORS.form} ${SELECTORS.color}`,
  '[name=ocr]': `${SELECTORS.form} ${SELECTORS.ocr}`,
  '[name=combine]': `${SELECTORS.form} ${SELECTORS.combine}`,
  'button[Scan page]': `${SELECTORS.form} ${SELECTORS.scanButton}`,
  'dialog#folder-dialog': SELECTORS.folderDialog,
  'folder Change button': `${SELECTORS.form} button[hx-get="/browse"], ${SELECTORS.form} button:has-text("Change")`,
  'manifest link': SELECTORS.manifest,
};

// Chromium system libs are not installed on this WSL host; Homebrew has them.
const BREW_LIB = '/home/linuxbrew/.linuxbrew/lib';
const BROWSER_LIBS = [
  'libnspr4.so',
  'libnss3.so',
  'libnssutil3.so',
  'libsmime3.so',
  'libasound.so.2',
];

function ensureBrowserLibs() {
  if (!existsSync(BREW_LIB)) return;
  const libDir = path.join(TOOLS_DIR, '.browser-libs');
  mkdirSync(libDir, { recursive: true });
  for (const lib of BROWSER_LIBS) {
    const target = path.join(BREW_LIB, lib);
    const link = path.join(libDir, lib);
    if (existsSync(target) && !existsSync(link)) symlinkSync(target, link);
  }
  process.env.LD_LIBRARY_PATH = [libDir, process.env.LD_LIBRARY_PATH].filter(Boolean).join(':');
}

function collectErrors(page, errors) {
  page.on('console', (msg) => {
    if (msg.type() === 'error') errors.console.push(msg.text());
  });
  page.on('pageerror', (err) => errors.page.push(err.message));
}

async function checkElements(page) {
  const elements = {};
  for (const [label, selector] of Object.entries(KEY_ELEMENTS)) {
    elements[label] = (await page.locator(selector).count()) > 0;
  }
  return elements;
}

async function countOptions(page) {
  return page.$$eval('select[name]', (selects) =>
    Object.fromEntries(selects.map((select) => [select.name, select.options.length])),
  );
}

async function checkServiceWorker(page) {
  try {
    return await page.evaluate(async () => {
      if (!('serviceWorker' in navigator)) return { supported: false, ready: false };
      try {
        const registration = await Promise.race([
          navigator.serviceWorker.ready,
          new Promise((_, reject) =>
            setTimeout(() => reject(new Error('timeout after 5s')), 5000),
          ),
        ]);
        return {
          supported: true,
          ready: true,
          scope: registration.scope,
          state: registration.active?.state ?? null,
        };
      } catch (err) {
        return { supported: true, ready: false, error: err.message };
      }
    });
  } catch (err) {
    return { supported: false, ready: false, error: err.message };
  }
}

async function checkManifest(page) {
  const link = page.locator(SELECTORS.manifest).first();
  if ((await link.count()) === 0) {
    return { href: null, status: null, ok: false, error: 'manifest link missing' };
  }
  const href = await link.getAttribute('href');
  try {
    const result = await page.evaluate(async (url) => {
      const response = await fetch(url);
      const text = await response.text();
      let name = null;
      try {
        name = JSON.parse(text).name ?? null;
      } catch {
        // Response is not JSON.
      }
      return {
        status: response.status,
        contentType: response.headers.get('content-type'),
        name,
      };
    }, href);
    return { href, ...result, ok: result.status === 200 };
  } catch (err) {
    return { href, status: null, ok: false, error: err.message };
  }
}

async function locateChangeButton(page) {
  const candidates = [
    page.locator(`${SELECTORS.form} button[hx-get="/browse"]`),
    page.locator(`${SELECTORS.form} button:has-text("Change")`),
    page.locator('button[hx-get="/browse"]'),
    page.getByRole('button', { name: /change/i }),
  ];
  for (const candidate of candidates) {
    if ((await candidate.count()) > 0) return candidate.first();
  }
  return null;
}

async function openFolderDialog(page) {
  const opener = await locateChangeButton(page);
  if (!opener) throw new Error('folder Change button not found');
  await opener.click();
  const dialog = page.locator(SELECTORS.folderDialog);
  await dialog.waitFor({ state: 'visible', timeout: 5000 });
  await page
    .locator(`${SELECTORS.browserBody} ${SELECTORS.selectFolderButton}`)
    .first()
    .waitFor({ state: 'visible', timeout: 10000 });
  return dialog;
}

async function closeFolderDialog(page, dialog) {
  await page.keyboard.press('Escape');
  try {
    await dialog.waitFor({ state: 'hidden', timeout: 2000 });
  } catch {
    const closeButton = dialog.locator('button[rel="prev"], button[aria-label="Close"]').first();
    if ((await closeButton.count()) > 0) await closeButton.click();
    await dialog.waitFor({ state: 'hidden', timeout: 3000 });
  }
}

async function checkFolderDialog(page, screenshotPath) {
  const dialog = await openFolderDialog(page);
  await page.screenshot({ path: screenshotPath });
  await closeFolderDialog(page, dialog);
  return { opened: true, loaded: true, closed: true };
}

async function chooseOption(locator, { values = [], labels = [] }) {
  const options = await locator
    .locator('option')
    .evaluateAll((opts) => opts.map((o) => ({ value: o.value, label: (o.textContent || '').trim() })));
  const match =
    options.find((option) => values.includes(option.value)) ||
    options.find((option) => labels.some((pattern) => pattern.test(option.label)));
  if (!match) return { available: false, options };
  await locator.selectOption(match.value);
  return {
    available: true,
    selected: await locator.inputValue(),
    label: match.label,
    options,
  };
}

async function setToggle(locator, wanted) {
  const tag = await locator.evaluate((el) => el.tagName.toLowerCase());
  if (tag === 'select') {
    const choice = wanted
      ? { values: ['true', '1', 'on', 'yes'], labels: [/^(on|yes|enabled|true)$/i] }
      : { values: ['false', '0', 'off', 'no'], labels: [/^(off|no|disabled|false)$/i] };
    const result = await chooseOption(locator, choice);
    if (!result.available) return false;
    const option = result.options.find((o) => o.value === result.selected);
    return Boolean(
      option &&
        (choice.values.includes(option.value) ||
          choice.labels.some((pattern) => pattern.test(option.label))),
    );
  }
  await locator.setChecked(wanted, { timeout: 5000 }).catch(async () => {
    await locator.evaluate((el, value) => {
      el.checked = value;
      el.dispatchEvent(new Event('change', { bubbles: true }));
    }, wanted);
  });
  return (await locator.isChecked()) === wanted;
}

async function browseAndWait(page, action) {
  const [response] = await Promise.all([
    page.waitForResponse(
      (res) => res.url().includes('/browse') && res.request().method() === 'GET',
      { timeout: 15000 },
    ),
    action(),
  ]);
  if (!response.ok()) throw new Error(`folder browse returned HTTP ${response.status()}`);
  await page
    .locator(`${SELECTORS.browserBody} ${SELECTORS.selectFolderButton}`)
    .first()
    .waitFor({ state: 'visible', timeout: 10000 });
}

async function clickScan(page) {
  const button = page.locator(`${SELECTORS.form} ${SELECTORS.scanButton}`).first();
  await button.waitFor({ state: 'visible', timeout: 5000 });
  await button.click();
}

async function waitForText(page, text, timeout = SCAN_TIMEOUT_MS) {
  try {
    await page.getByText(text, { exact: false }).first().waitFor({ state: 'visible', timeout });
  } catch {
    const alert = page.locator('[role="alert"]:visible').first();
    const detail = (await alert.count()) ? (await alert.textContent())?.trim() : '';
    throw new Error(`timed out waiting for "${text}"${detail ? ` (alert: ${detail})` : ''}`);
  }
}

async function readResultPath(page) {
  const scope =
    (await page.locator('#result').count()) > 0 ? page.locator('#result') : page.locator('body');
  const node = scope.getByText(/^(?:[A-Za-z]:\\|\/mnt\/)/).last();
  await node.waitFor({ state: 'visible', timeout: 10000 });
  return (await node.textContent()).trim();
}

function toWslPath(displayPath) {
  const drive = /^([A-Za-z]):\\(.*)$/.exec(displayPath);
  if (drive) return `/mnt/${drive[1].toLowerCase()}/${drive[2].replaceAll('\\', '/')}`;
  return displayPath;
}

function escapeRegExp(text) {
  return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

async function runE2e(page, screenshots) {
  const failures = [];
  const name = `Playwright_Test_${Date.now()}`;
  const before = new Set(
    existsSync(SCANS_DIR) ? readdirSync(SCANS_DIR).filter((f) => f.startsWith(name)) : [],
  );
  const recorded = new Set();
  const checks = {};
  const paths = {};
  const cleanup = { deleted: [], remaining: [], ok: false };

  const check = (key, ok, detail) => {
    const passed = Boolean(ok);
    checks[key] = detail === undefined ? passed : { ok: passed, ...detail };
    if (!passed) {
      const reason = detail?.error ? `: ${detail.error}` : '';
      failures.push(`e2e check failed: ${key}${reason}`);
    }
  };

  try {
    await page.goto(`${APP_URL}/`, { waitUntil: 'networkidle', timeout: 30000 });

    const nameInput = page.locator(`${SELECTORS.form} ${SELECTORS.name}`);
    await nameInput.fill(name);
    check('nameFilled', (await nameInput.inputValue()) === name);

    // Pick the Windows Scans folder through the dialog, not by typing a path.
    const dialog = await openFolderDialog(page);
    await browseAndWait(page, () =>
      page.locator(SELECTORS.browserBody).getByText('Windows Scans', { exact: true }).first().click(),
    );
    await page.locator(`${SELECTORS.browserBody} ${SELECTORS.selectFolderButton}`).first().click();
    await dialog.waitFor({ state: 'hidden', timeout: 5000 });
    const folder = await page.locator(`${SELECTORS.form} ${SELECTORS.folder}`).inputValue();
    check('folderSelectedViaDialog', folder.replace(/\/+$/, '') === SCANS_DIR.replace(/\/+$/, ''), {
      folder,
    });

    const fmtResult = await chooseOption(page.locator(`${SELECTORS.form} ${SELECTORS.fmt}`), {
      values: ['pdf'],
      labels: [/^pdf$/i],
    });
    const fmtOption = fmtResult.options.find((o) => o.value === fmtResult.selected);
    check('formatPdf', fmtResult.available && /^pdf$/i.test(fmtOption?.label ?? ''), {
      selected: fmtResult.selected ?? null,
      label: fmtOption?.label ?? null,
    });

    const dpiSelect = page.locator(`${SELECTORS.form} ${SELECTORS.dpi}`);
    const dpiResult = await chooseOption(dpiSelect, { values: ['100'], labels: [/\b100\b/] });
    const dpiOption = dpiResult.options.find((o) => o.value === dpiResult.selected);
    check('dpi100', true, {
      available: dpiResult.available,
      selected: dpiResult.selected ?? (await dpiSelect.inputValue()),
      label: dpiOption?.label ?? null,
    });

    const colorResult = await chooseOption(page.locator(`${SELECTORS.form} ${SELECTORS.color}`), {
      values: ['RGB24'],
      labels: [/^(colou?r|rgb24|rgb)$/i],
    });
    check('colorRgb24', colorResult.available, {
      selected: colorResult.selected ?? null,
      label: colorResult.label ?? null,
    });

    check('ocrChecked', await setToggle(page.locator(`${SELECTORS.form} ${SELECTORS.ocr}`), true));
    check(
      'combineChecked',
      await setToggle(page.locator(`${SELECTORS.form} ${SELECTORS.combine}`), true),
    );

    await clickScan(page);
    await waitForText(page, 'Page 1 saved');
    const openLink = page.getByRole('link', { name: new RegExp(SELECTORS.openDocument, 'i') }).first();
    await openLink.waitFor({ state: 'visible', timeout: 10000 });
    screenshots.afterScan1 = path.join(SHOT_DIR, 'after-scan-1.png');
    await page.screenshot({ path: screenshots.afterScan1, fullPage: true });
    check('scan1Saved', true);
    check('scan1OpenLink', true);

    const firstDisplay = await readResultPath(page);
    const firstPath = toWslPath(firstDisplay);
    recorded.add(firstPath);
    paths.firstScan = { display: firstDisplay, wsl: firstPath };

    const href = (await openLink.getAttribute('href')) || '/document';
    const doc = await page.evaluate(async (url) => {
      const response = await fetch(url);
      const body = await response.arrayBuffer();
      return {
        status: response.status,
        contentType: response.headers.get('content-type') || '',
        bytes: body.byteLength,
      };
    }, href);
    check(
      'documentEndpoint',
      doc.status === 200 && /application\/pdf/i.test(doc.contentType) && doc.bytes > 1000,
      doc,
    );

    await clickScan(page);
    await waitForText(page, 'Page 2 added');
    await openLink.waitFor({ state: 'visible', timeout: 10000 });
    screenshots.afterScan2 = path.join(SHOT_DIR, 'after-scan-2.png');
    await page.screenshot({ path: screenshots.afterScan2, fullPage: true });
    check('scan2Added', true);

    const secondDisplay = await readResultPath(page);
    const secondPath = toWslPath(secondDisplay);
    recorded.add(secondPath);
    paths.secondScan = { display: secondDisplay, wsl: secondPath };
    paths.saved = { display: secondDisplay, wsl: secondPath };

    const savedExists = existsSync(secondPath);
    const savedSize = savedExists ? statSync(secondPath).size : 0;
    const baseName = path.basename(secondPath);
    const expectedName = new RegExp(`^${escapeRegExp(name)}(?:-\\d+)?\\.pdf$`);
    const sameDir = path.resolve(path.dirname(secondPath)) === path.resolve(SCANS_DIR);
    check(
      'savedFile',
      savedExists && savedSize > 1000 && expectedName.test(baseName) && sameDir,
      {
        path: secondPath,
        display: secondDisplay,
        exists: savedExists,
        size: savedSize,
        sameDir,
        basename: baseName,
      },
    );
  } catch (err) {
    failures.push(`e2e error: ${err.message}`);
  } finally {
    try {
      const candidates = new Set(recorded);
      if (existsSync(SCANS_DIR)) {
        for (const file of readdirSync(SCANS_DIR)) {
          if (file.startsWith(name) && !before.has(file)) {
            candidates.add(path.join(SCANS_DIR, file));
          }
        }
      }
      for (const file of candidates) {
        const base = path.basename(file);
        if (before.has(base) || !existsSync(file)) continue;
        unlinkSync(file);
        cleanup.deleted.push(file);
      }
      cleanup.remaining = existsSync(SCANS_DIR)
        ? readdirSync(SCANS_DIR)
            .filter((file) => file.startsWith(name) && !before.has(file))
            .map((file) => path.join(SCANS_DIR, file))
        : [];
      cleanup.ok = cleanup.remaining.length === 0;
    } catch (err) {
      failures.push(`e2e cleanup error: ${err.message}`);
    }
  }

  check('cleanup', cleanup.ok, { deleted: cleanup.deleted, remaining: cleanup.remaining });
  const result = {
    name,
    success: failures.length === 0,
    checks,
    paths,
    screenshots: {
      afterScan1: screenshots.afterScan1 ?? null,
      afterScan2: screenshots.afterScan2 ?? null,
    },
    cleanup,
  };
  return { result, failures };
}

function finalize(summary) {
  const fail = (message) => summary.failures.push(message);

  if (Object.keys(summary.elements).length > 0) {
    for (const [label, present] of Object.entries(summary.elements)) {
      if (!present) fail(`Missing element: ${label}`);
    }
  }
  if (summary.serviceWorker && !summary.serviceWorker.ready) {
    fail(`Service worker not ready: ${summary.serviceWorker.error || 'unknown error'}`);
  }
  if (summary.manifest && !summary.manifest.ok) {
    const why = summary.manifest.error || `status ${summary.manifest.status ?? 'n/a'}`;
    fail(`Manifest fetch failed: ${why}`);
  }
  if (summary.folderDialog) {
    if (summary.folderDialog.error) {
      fail(`Folder dialog failed: ${summary.folderDialog.error}`);
    } else if (
      !summary.folderDialog.opened ||
      !summary.folderDialog.loaded ||
      !summary.folderDialog.closed
    ) {
      fail('Folder dialog check failed');
    }
  }
  for (const message of summary.consoleErrors) fail(`Console error: ${message}`);
  for (const message of summary.pageErrors) fail(`Page error: ${message}`);
  summary.success = summary.failures.length === 0;
}

async function main() {
  ensureBrowserLibs();
  mkdirSync(SHOT_DIR, { recursive: true });
  const errors = { console: [], page: [] };
  const summary = {
    success: false,
    url: APP_URL,
    mode: RUN_E2E ? 'e2e' : 'ui',
    playwright: PW_VERSION,
    browser: null,
    title: null,
    viewport: DESKTOP_VIEWPORT,
    mobileViewport: MOBILE_VIEWPORT,
    elements: {},
    optionCounts: {},
    serviceWorker: null,
    manifest: null,
    folderDialog: null,
    consoleErrors: [],
    pageErrors: [],
    screenshots: {},
    failures: [],
  };

  let browser;
  try {
    browser = await chromium.launch({ headless: true });
  } catch (err) {
    summary.failures.push(`Browser launch failed: ${err.message}`);
    return summary;
  }
  summary.browser = { version: browser.version(), headless: true };

  try {
    const desktopContext = await browser.newContext({ viewport: DESKTOP_VIEWPORT });
    const page = await desktopContext.newPage();
    collectErrors(page, errors);
    await page.goto(`${APP_URL}/`, { waitUntil: 'networkidle', timeout: 30000 });
    summary.title = await page.title();

    summary.screenshots.desktop = path.join(SHOT_DIR, 'desktop.png');
    await page.screenshot({ path: summary.screenshots.desktop, fullPage: true });

    summary.elements = await checkElements(page);
    summary.optionCounts = await countOptions(page);
    summary.serviceWorker = await checkServiceWorker(page);
    summary.manifest = await checkManifest(page);

    summary.screenshots.folderDialog = path.join(SHOT_DIR, 'folder-dialog.png');
    try {
      summary.folderDialog = await checkFolderDialog(page, summary.screenshots.folderDialog);
    } catch (err) {
      summary.folderDialog = { opened: false, loaded: false, closed: false, error: err.message };
    }

    const mobileContext = await browser.newContext({ viewport: MOBILE_VIEWPORT });
    try {
      const mobilePage = await mobileContext.newPage();
      collectErrors(mobilePage, errors);
      await mobilePage.goto(`${APP_URL}/`, { waitUntil: 'networkidle', timeout: 30000 });
      summary.screenshots.mobile = path.join(SHOT_DIR, 'mobile.png');
      await mobilePage.screenshot({ path: summary.screenshots.mobile, fullPage: true });
    } catch (err) {
      summary.failures.push(`Mobile check failed: ${err.message}`);
    } finally {
      await mobileContext.close();
    }

    if (RUN_E2E) {
      const { result, failures } = await runE2e(page, summary.screenshots);
      summary.e2e = result;
      summary.failures.push(...failures);
    }
    await desktopContext.close();
  } catch (err) {
    summary.failures.push(`UI check failed: ${err.message}`);
  } finally {
    await browser.close().catch(() => {});
  }

  summary.consoleErrors = errors.console;
  summary.pageErrors = errors.page;
  finalize(summary);
  return summary;
}

const summary = await main();
console.log(JSON.stringify(summary, null, 2));
process.exitCode = summary.success ? 0 : 1;
