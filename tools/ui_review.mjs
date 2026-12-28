#!/usr/bin/env node
// Independent visual, UX, and accessibility review harness for the Scanbox UI.
// Usage: node ui_review.mjs
// Env:
//   APP_URL       default http://127.0.0.1:8765
//   REVIEW_LABEL  output folder name under tools/review/ (default "current")
//   REVIEW_SCAN=1 optional real scan to capture the success state (default off)
import { chromium } from 'playwright';
import { createRequire } from 'node:module';
import {
  existsSync,
  mkdirSync,
  readFileSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const require = createRequire(import.meta.url);
const TOOLS_DIR = path.dirname(fileURLToPath(import.meta.url));
const APP_URL = (process.env.APP_URL || 'http://127.0.0.1:8765').replace(/\/+$/, '');
const LABEL = (process.env.REVIEW_LABEL || 'current').replace(/[^A-Za-z0-9._-]+/g, '-');
const REVIEW_DIR = path.join(TOOLS_DIR, 'review', LABEL);
const RUN_SCAN = process.env.REVIEW_SCAN === '1';
const AXE_SOURCE = readFileSync(require.resolve('axe-core/axe.min.js'), 'utf8');
const AXE_VERSION = JSON.parse(
  readFileSync(require.resolve('axe-core/package.json'), 'utf8'),
).version;
const PW_VERSION = JSON.parse(
  readFileSync(path.join(TOOLS_DIR, 'node_modules/playwright/package.json'), 'utf8'),
).version;

const DESKTOP = { width: 1280, height: 900 };
const MOBILE = { width: 390, height: 844 };
const NARROW = { width: 320, height: 700 };
const GOTO = { waitUntil: 'networkidle', timeout: 30000 };
const SCAN_TIMEOUT_MS = 120000;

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

function collectErrors(page, errors, state) {
  page.on('console', (msg) => {
    if (msg.type() === 'error') errors.console.push(`${state}: ${msg.text()}`);
  });
  page.on('pageerror', (err) => errors.page.push(`${state}: ${err.message}`));
}

async function injectAxe(page) {
  await page.addScriptTag({ content: AXE_SOURCE });
}

async function runAxe(page, state) {
  const raw = await page.evaluate(async () => {
    const results = await window.axe.run(document, { resultTypes: ['violations'] });
    return results.violations;
  });
  const violations = raw.map((v) => ({
    id: v.id,
    impact: v.impact,
    help: v.help,
    helpUrl: v.helpUrl,
    tags: v.tags,
    nodes: v.nodes.length,
    targets: v.nodes.slice(0, 4).map((n) => ({
      target: n.target,
      summary: (n.failureSummary || '').split('\n').slice(0, 2).join(' | '),
    })),
  }));
  const serious = violations.filter((v) => v.impact === 'serious' || v.impact === 'critical');
  return {
    state,
    violationCount: violations.length,
    nodeCount: violations.reduce((sum, v) => sum + v.nodes, 0),
    seriousCount: serious.length,
    seriousIds: serious.map((v) => v.id),
    violations,
  };
}

async function screenshot(page, name, { fullPage = true } = {}) {
  const file = path.join(REVIEW_DIR, name);
  await page.screenshot({ path: file, fullPage });
  return file;
}

async function gotoApp(page) {
  await page.goto(`${APP_URL}/`, GOTO);
  await page.waitForTimeout(150);
}

// ---- Page-side inspection helpers (run inside the browser) ----

async function inspectTypographyAndColors(page) {
  return page.evaluate(() => {
    const parseColor = (value) => {
      const m = /rgba?\(([^)]+)\)/.exec(value || '');
      if (!m) return null;
      const parts = m[1].split(/[,\s/]+/).filter(Boolean).map(Number);
      return { r: parts[0], g: parts[1], b: parts[2], a: parts[3] ?? 1 };
    };
    const effectiveBg = (el) => {
      let node = el;
      while (node && node.nodeType === 1) {
        const bg = parseColor(getComputedStyle(node).backgroundColor);
        if (bg && bg.a > 0) return `rgba(${bg.r}, ${bg.g}, ${bg.b}, ${bg.a})`;
        node = node.parentElement;
      }
      return 'transparent';
    };
    const describe = (el) => {
      if (!el) return null;
      const cs = getComputedStyle(el);
      const rect = el.getBoundingClientRect();
      return {
        tag: el.tagName.toLowerCase(),
        color: cs.color,
        backgroundColor: effectiveBg(el),
        fontSize: cs.fontSize,
        fontWeight: cs.fontWeight,
        lineHeight: cs.lineHeight,
        letterSpacing: cs.letterSpacing,
        fontFamily: cs.fontFamily,
        borderRadius: cs.borderRadius,
        padding: cs.padding,
        border: `${cs.borderTopWidth} ${cs.borderTopStyle} ${cs.borderTopColor}`,
        boxShadow: cs.boxShadow,
        rect: { x: Math.round(rect.x), y: Math.round(rect.y), w: Math.round(rect.width), h: Math.round(rect.height) },
      };
    };
    const scanButton = Array.from(document.querySelectorAll('button, a')).find((el) =>
      /scan page/i.test(el.textContent || ''),
    ) || document.querySelector('form button[type="submit"], #scanform button');
    const secondary =
      document.querySelector('.tagline') ||
      document.querySelector('header small') ||
      document.querySelector('small') ||
      document.querySelector('p');
    const card =
      document.querySelector('.scan-card') ||
      document.querySelector('form article') ||
      document.querySelector('article');
    const field = document.querySelector('input[name="name"], input[type="text"], input:not([type="hidden"])');
    const select = document.querySelector('select');
    return {
      prefersDark: window.matchMedia('(prefers-color-scheme: dark)').matches,
      fonts: {
        h1: getComputedStyle(document.querySelector('h1') || document.body).fontFamily,
        body: getComputedStyle(document.body).fontFamily,
      },
      elements: {
        body: describe(document.body),
        h1: describe(document.querySelector('h1')),
        secondaryText: describe(secondary),
        primaryButton: describe(scanButton),
        card: describe(card),
        field: describe(field),
        select: describe(select),
      },
    };
  });
}

async function inspectAccessibleNames(page) {
  return page.evaluate(() => {
    const clean = (text) => (text || '').replace(/\s+/g, ' ').trim();
    const labelText = (label, control) => {
      const clone = label.cloneNode(true);
      clone.querySelectorAll('input,select,textarea,button,script,style,svg').forEach((n) => n.remove());
      const own = clean(clone.textContent);
      if (own) return own;
      // Label may only wrap the control and rely on text outside; fall back to full label text.
      if (control && label.contains(control)) return '';
      return clean(label.textContent);
    };
    const byIds = (ids) =>
      clean(
        ids
          .split(/\s+/)
          .map((id) => document.getElementById(id))
          .filter(Boolean)
          .map((n) => n.textContent)
          .join(' '),
      );
    const nameFor = (el) => {
      const labelledby = el.getAttribute('aria-labelledby');
      if (labelledby) {
        const text = byIds(labelledby);
        if (text) return { name: text, source: 'aria-labelledby' };
      }
      const ariaLabel = clean(el.getAttribute('aria-label'));
      if (ariaLabel) return { name: ariaLabel, source: 'aria-label' };
      const tag = el.tagName.toLowerCase();
      if (tag === 'input' || tag === 'select' || tag === 'textarea') {
        const type = (el.getAttribute('type') || '').toLowerCase();
        if (tag === 'input' && (type === 'submit' || type === 'button' || type === 'reset')) {
          const value = clean(el.value);
          if (value) return { name: value, source: 'value' };
        }
        if (tag === 'input' && type === 'image') {
          const alt = clean(el.getAttribute('alt'));
          if (alt) return { name: alt, source: 'alt' };
        }
        const labels = el.labels ? Array.from(el.labels) : [];
        const text = clean(labels.map((l) => labelText(l, el)).filter(Boolean).join(' '));
        if (text) return { name: text, source: 'label' };
      } else {
        const text = clean(el.innerText || el.textContent);
        if (text) return { name: text, source: 'text' };
        const imgAlt = clean(el.querySelector('img[alt]')?.getAttribute('alt'));
        if (imgAlt) return { name: imgAlt, source: 'img-alt' };
      }
      const title = clean(el.getAttribute('title'));
      if (title) return { name: title, source: 'title' };
      return { name: '', source: null };
    };
    const controls = Array.from(
      document.querySelectorAll('input, select, textarea, button'),
    ).filter((el) => !(el.tagName === 'INPUT' && (el.type || '').toLowerCase() === 'hidden'));
    const results = controls.map((el) => {
      const { name, source } = nameFor(el);
      const rect = el.getBoundingClientRect();
      const cs = getComputedStyle(el);
      return {
        tag: el.tagName.toLowerCase(),
        type: el.getAttribute('type') || '',
        id: el.id || null,
        nameAttr: el.getAttribute('name') || null,
        accessibleName: name,
        nameSource: source,
        visible: rect.width > 0 && rect.height > 0 && cs.visibility !== 'hidden' && cs.display !== 'none',
        html: el.outerHTML.replace(/\s+/g, ' ').slice(0, 180),
      };
    });
    return {
      total: results.length,
      unnamed: results.filter((r) => !r.accessibleName),
      controls: results,
    };
  });
}

async function inspectTabOrder(page, steps = 12) {
  await page.evaluate(() => {
    if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
    window.scrollTo(0, 0);
  });
  const sequence = [];
  for (let i = 0; i < steps; i += 1) {
    await page.keyboard.press('Tab');
    // Let focus transition (box-shadow/outline) settle before sampling computed style.
    await page.waitForTimeout(180);
    const info = await page.evaluate(() => {
      const el = document.activeElement;
      if (!el) return null;
      const cs = getComputedStyle(el);
      const rect = el.getBoundingClientRect();
      const name =
        el.getAttribute('aria-label') ||
        (el.labels && el.labels.length ? Array.from(el.labels).map((l) => l.textContent.trim()).join(' ').replace(/\s+/g, ' ') : '') ||
        (el.innerText || el.value || el.getAttribute('title') || '').replace(/\s+/g, ' ').trim();
      const alphaOf = (color) => {
        const nums = (color.match(/[\d.]+/g) || []).map(Number);
        return nums.length >= 4 ? nums[3] : 1;
      };
      const outlineVisible =
        cs.outlineStyle !== 'none' && parseFloat(cs.outlineWidth) > 0 && alphaOf(cs.outlineColor) > 0;
      // A box-shadow counts only if some layer has a non-zero length and a non-transparent color.
      const shadowVisible = (cs.boxShadow || 'none')
        .split(/,(?![^()]*\))/)
        .some((layer) => {
          if (!layer.trim() || layer.trim() === 'none') return false;
          const colorMatch = /rgba?\([^)]*\)/.exec(layer);
          if (colorMatch && alphaOf(colorMatch[0]) === 0) return false;
          const lengths = layer
            .replace(/rgba?\([^)]*\)/, '')
            .trim()
            .split(/\s+/)
            .map(parseFloat)
            .filter((n) => !Number.isNaN(n));
          return lengths.some((n) => n > 0);
        });
      return {
        tag: el.tagName.toLowerCase(),
        type: el.getAttribute('type') || '',
        id: el.id || null,
        nameAttr: el.getAttribute('name') || null,
        label: name.slice(0, 80),
        isBody: el === document.body,
        focusVisibleMatches: el.matches(':focus-visible'),
        outline: `${cs.outlineStyle} ${cs.outlineWidth} ${cs.outlineColor}`,
        boxShadow: cs.boxShadow,
        hasFocusIndicator: outlineVisible || shadowVisible,
        rect: { x: Math.round(rect.x), y: Math.round(rect.y), w: Math.round(rect.width), h: Math.round(rect.height) },
      };
    });
    sequence.push({ step: i + 1, ...info });
  }
  const usable = sequence.filter((s) => s && !s.isBody);
  return {
    steps: sequence.length,
    sequence,
    stepsWithoutIndicator: usable.filter((s) => !s.hasFocusIndicator).length,
    focusIndicatorsPresent: usable.length > 0 && usable.some((s) => s.hasFocusIndicator),
  };
}

async function inspectTapTargets(page) {
  return page.evaluate(() => {
    const clean = (t) => (t || '').replace(/\s+/g, ' ').trim();
    const labelOf = (el) => {
      const aria = clean(el.getAttribute('aria-label'));
      if (aria) return aria;
      if (el.labels && el.labels.length) {
        const clones = Array.from(el.labels).map((l) => {
          const c = l.cloneNode(true);
          c.querySelectorAll('input,select,textarea,button,svg').forEach((n) => n.remove());
          return clean(c.textContent);
        });
        const text = clean(clones.filter(Boolean).join(' '));
        if (text) return text;
      }
      return clean(el.innerText || el.value || el.getAttribute('name') || el.id || '');
    };
    const controls = Array.from(
      document.querySelectorAll('button, select, input, textarea'),
    ).filter((el) => !(el.tagName === 'INPUT' && (el.type || '').toLowerCase() === 'hidden'));
    const entries = controls.map((el) => {
      const rect = el.getBoundingClientRect();
      const cs = getComputedStyle(el);
      const visible =
        rect.width > 0 && rect.height > 0 && cs.visibility !== 'hidden' && cs.display !== 'none' && parseFloat(cs.opacity || '1') > 0;
      const type = (el.getAttribute('type') || '').toLowerCase();
      let effectiveRect = rect;
      let effectiveSource = 'self';
      const label = el.closest('label');
      if ((type === 'checkbox' || type === 'radio') && label) {
        const lr = label.getBoundingClientRect();
        if (lr.width * lr.height > rect.width * rect.height) {
          effectiveRect = lr;
          effectiveSource = 'label';
        }
      }
      return {
        tag: el.tagName.toLowerCase(),
        type,
        id: el.id || null,
        nameAttr: el.getAttribute('name') || null,
        label: labelOf(el).slice(0, 60),
        visible,
        width: Math.round(rect.width * 10) / 10,
        height: Math.round(rect.height * 10) / 10,
        effectiveWidth: Math.round(effectiveRect.width * 10) / 10,
        effectiveHeight: Math.round(effectiveRect.height * 10) / 10,
        effectiveSource,
        meets40: effectiveRect.height >= 40,
      };
    });
    const visibleEntries = entries.filter((e) => e.visible);
    const below40 = visibleEntries.filter((e) => !e.meets40);
    return {
      thresholdPx: 40,
      totalVisible: visibleEntries.length,
      below40Count: below40.length,
      below40,
      entries: visibleEntries,
    };
  });
}

async function inspectOverflowAndNarrow(page) {
  return page.evaluate(() => {
    const vw = window.innerWidth;
    const clean = (t) => (t || '').replace(/\s+/g, ' ').trim();
    const describe = (el) => {
      const rect = el.getBoundingClientRect();
      const cs = getComputedStyle(el);
      const type = (el.getAttribute('type') || '').toLowerCase();
      let label = clean(el.getAttribute('aria-label')) || clean(el.innerText || el.value || el.getAttribute('name') || el.id || '');
      if (el.labels && el.labels.length) {
        const c = el.labels[0].cloneNode(true);
        c.querySelectorAll('input,select,textarea,button,svg').forEach((n) => n.remove());
        const t = clean(c.textContent);
        if (t) label = t;
      }
      return {
        tag: el.tagName.toLowerCase(),
        type,
        id: el.id || null,
        nameAttr: el.getAttribute('name') || null,
        label: label.slice(0, 60),
        visible: rect.width > 0 && rect.height > 0 && cs.visibility !== 'hidden' && cs.display !== 'none',
        rect: { x: Math.round(rect.x * 10) / 10, y: Math.round(rect.y * 10) / 10, w: Math.round(rect.width * 10) / 10, h: Math.round(rect.height * 10) / 10 },
        right: Math.round(rect.right * 10) / 10,
        left: Math.round(rect.left * 10) / 10,
      };
    };
    const controls = Array.from(
      document.querySelectorAll('input, select, textarea, button'),
    ).filter(
      (el) =>
        !(el.tagName === 'INPUT' && (el.type || '').toLowerCase() === 'hidden') &&
        // Controls inside a closed dialog are intentionally not rendered.
        !el.closest('dialog:not([open])'),
    );
    const described = controls.map((el) => ({ el, ...describe(el) }));

    const overflow = document.documentElement.scrollWidth > vw + 1;
    const offenders = Array.from(document.querySelectorAll('body *'))
      .map((el) => {
        const rect = el.getBoundingClientRect();
        return { el, rect };
      })
      .filter(({ rect }) => rect.width > 0 && rect.height > 0 && (rect.right > vw + 1 || rect.left < -1))
      .slice(0, 12)
      .map(({ el, rect }) => ({
        tag: el.tagName.toLowerCase(),
        id: el.id || null,
        className: (el.className && typeof el.className === 'string' ? el.className : '').slice(0, 60),
        left: Math.round(rect.left),
        right: Math.round(rect.right),
        width: Math.round(rect.width),
        text: clean(el.textContent).slice(0, 60),
      }));

    const hiddenControls = [];
    const concealedWithLabel = [];
    const outsideControls = [];
    for (const c of described) {
      if (!c.visible) {
        // A visually hidden checkbox/radio inside a visible label is an acceptable custom control.
        const label = (c.type === 'checkbox' || c.type === 'radio') ? c.el.closest('label') : null;
        const lr = label?.getBoundingClientRect();
        if (lr && lr.width > 0 && lr.height > 0) {
          concealedWithLabel.push({ tag: c.tag, type: c.type, nameAttr: c.nameAttr, id: c.id });
        } else {
          hiddenControls.push({ tag: c.tag, type: c.type, nameAttr: c.nameAttr, id: c.id, label: c.label });
        }
        continue;
      }
      if (c.left < -1 || c.right > vw + 1) {
        outsideControls.push({ tag: c.tag, type: c.type, nameAttr: c.nameAttr, id: c.id, label: c.label, left: c.left, right: c.right });
      }
    }

    // Pairwise overlap among visible controls (ignore containment).
    const overlaps = [];
    const vis = described.filter((c) => c.visible);
    for (let i = 0; i < vis.length; i += 1) {
      for (let j = i + 1; j < vis.length; j += 1) {
        const a = vis[i].rect;
        const b = vis[j].rect;
        const ix = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x);
        const iy = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y);
        if (ix > 2 && iy > 2) {
          const aContainsB = a.x <= b.x && a.y <= b.y && a.x + a.w >= b.x + b.w && a.y + a.h >= b.y + b.h;
          const bContainsA = b.x <= a.x && b.y <= a.y && b.x + b.w >= a.x + a.w && b.y + b.h >= a.y + a.h;
          if (!aContainsB && !bContainsA) {
            overlaps.push({
              a: `${vis[i].tag}[${vis[i].nameAttr || vis[i].id || vis[i].label}]`,
              b: `${vis[j].tag}[${vis[j].nameAttr || vis[j].id || vis[j].label}]`,
              overlap: { w: Math.round(ix), h: Math.round(iy) },
            });
          }
        }
      }
    }

    // Primary action button: text clipping + overlap + bounds.
    const primaryEl =
      Array.from(document.querySelectorAll('button, input[type="submit"], a')).find((el) =>
        /scan page/i.test(el.textContent || el.value || ''),
      ) ||
      document.querySelector('#scanform button[hx-post], form button[type="submit"], form button');
    let primary = null;
    if (primaryEl) {
      const rect = primaryEl.getBoundingClientRect();
      const cs = getComputedStyle(primaryEl);
      const range = document.createRange();
      range.selectNodeContents(primaryEl);
      const textRect = rect.width > 0 && primaryEl.textContent.trim() ? range.getBoundingClientRect() : null;
      const paddingLeft = parseFloat(cs.paddingLeft) || 0;
      const paddingRight = parseFloat(cs.paddingRight) || 0;
      const contentLeft = rect.left + paddingLeft;
      const contentRight = rect.right - paddingRight;
      const textClippedHorizontally = Boolean(textRect) && (textRect.left < contentLeft - 1 || textRect.right > contentRight + 1);
      primary = {
        tag: primaryEl.tagName.toLowerCase(),
        label: clean(primaryEl.textContent || primaryEl.value).slice(0, 60),
        rect: { x: Math.round(rect.x), y: Math.round(rect.y), w: Math.round(rect.width), h: Math.round(rect.height) },
        scrollWidth: primaryEl.scrollWidth,
        clientWidth: primaryEl.clientWidth,
        scrollHeight: primaryEl.scrollHeight,
        clientHeight: primaryEl.clientHeight,
        clippedByScroll: primaryEl.scrollWidth > primaryEl.clientWidth + 1 || primaryEl.scrollHeight > primaryEl.clientHeight + 1,
        textClippedHorizontally,
        textRect: textRect ? { left: Math.round(textRect.left), right: Math.round(textRect.right) } : null,
        insideViewportHorizontally: rect.left >= -1 && rect.right <= vw + 1,
        visible: rect.width > 0 && rect.height > 0 && cs.visibility !== 'hidden',
        overlappingControls: overlaps.filter((o) => o.a.includes('button') || o.b.includes('button')),
      };
    }

    return {
      viewport: { width: vw, height: window.innerHeight },
      scrollWidth: document.documentElement.scrollWidth,
      overflow,
      offenders,
      controlCount: described.length,
      hiddenControls,
      concealedWithLabel,
      outsideControls,
      overlaps,
      primary,
    };
  });
}

async function inspectLayout(page) {
  return page.evaluate(() => {
    const clean = (t) => (t || '').replace(/\s+/g, ' ').trim();
    const rectOf = (el) => {
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) };
    };
    const styleOf = (el) => {
      if (!el) return null;
      const cs = getComputedStyle(el);
      return {
        fontSize: cs.fontSize,
        fontWeight: cs.fontWeight,
        lineHeight: cs.lineHeight,
        color: cs.color,
        backgroundColor: cs.backgroundColor,
        borderRadius: cs.borderRadius,
        padding: cs.padding,
        margin: cs.margin,
        gap: cs.gap,
        display: cs.display,
        gridTemplateColumns: cs.gridTemplateColumns,
      };
    };
    const pick = (selector, max = 3) =>
      Array.from(document.querySelectorAll(selector)).slice(0, max).map((el) => ({
        text: clean(el.textContent).slice(0, 50),
        rect: rectOf(el),
        style: styleOf(el),
      }));
    const byText = (selector, regex) =>
      Array.from(document.querySelectorAll(selector)).find((el) => regex.test(el.textContent || '')) || null;
    const primary = byText('button, a', /scan page/i) || document.querySelector('form button');
    const change = byText('button', /change/i);
    return {
      viewport: { width: window.innerWidth, height: window.innerHeight },
      doc: { scrollWidth: document.documentElement.scrollWidth, scrollHeight: document.documentElement.scrollHeight },
      h1: pick('h1', 1),
      header: pick('header, .topbar', 1),
      legends: pick('legend', 10),
      tagline: pick('.tagline, header small', 2),
      card: pick('.scan-card, form article, main > article', 1),
      fieldset: pick('fieldset', 6),
      inputs: pick('input:not([type="hidden"]), select', 20),
      buttons: pick('button, a', 10),
      primaryButton: primary ? { text: clean(primary.textContent), rect: rectOf(primary), style: styleOf(primary) } : null,
      folderPicker: pick('.folder-picker', 2),
      toggleCards: pick('.toggle-card', 4),
      result: pick('#result, [aria-live]', 2),
      changeButton: change ? { text: clean(change.textContent), rect: rectOf(change), style: styleOf(change) } : null,
    };
  });
}

// ---- Flows ----

async function scanButtonLocator(page) {
  const candidates = [
    page.locator('#scanform button:has-text("Scan page"), form button:has-text("Scan page"), button:has-text("Scan page")'),
    page.locator('#scanform button[hx-post="/scan"], form button[hx-post="/scan"]'),
    page.locator('#scanform button[type="submit"], form button[type="submit"]'),
  ];
  for (const candidate of candidates) {
    if ((await candidate.count()) > 0) return candidate.first();
  }
  // Last resort: the last button in the form (the Change button is usually first).
  const formButtons = page.locator('form button');
  const count = await formButtons.count();
  return formButtons.nth(Math.max(0, count - 1));
}

async function locateChangeButton(page) {
  const candidates = [
    page.locator('#scanform button[hx-get="/browse"], form button[hx-get="/browse"]'),
    page.locator('button:has-text("Change")'),
    page.getByRole('button', { name: /change|browse|folder/i }),
  ];
  for (const candidate of candidates) {
    if ((await candidate.count()) > 0) return candidate.first();
  }
  return null;
}

async function captureDialog(page, axeReports) {
  const opener = await locateChangeButton(page);
  if (!opener) throw new Error('folder Change button not found');
  await opener.click();
  const dialog = page.locator('dialog#folder-dialog, dialog[open], [role="dialog"]').first();
  await dialog.waitFor({ state: 'visible', timeout: 6000 });
  const selectButton = page.getByRole('button', { name: /select this folder/i }).first();
  await selectButton.waitFor({ state: 'visible', timeout: 12000 });
  await page.waitForTimeout(200);
  const shot = await screenshot(page, 'folder-dialog.png', { fullPage: false });
  await injectAxe(page);
  const axe = await runAxe(page, 'dialog');
  axeReports.dialog = axe;
  const metrics = await page.evaluate(() => {
    const dlg = document.querySelector('dialog[open], dialog, [role="dialog"]');
    const rect = dlg?.getBoundingClientRect();
    const article = dlg?.querySelector('article') || dlg;
    const ar = article?.getBoundingClientRect();
    const buttons = Array.from(dlg?.querySelectorAll('button, a') || []).map((el) => {
      const r = el.getBoundingClientRect();
      return {
        text: (el.innerText || el.getAttribute('aria-label') || '').replace(/\s+/g, ' ').trim().slice(0, 40),
        w: Math.round(r.width),
        h: Math.round(r.height),
      };
    });
    return {
      dialogRect: rect ? { x: Math.round(rect.x), y: Math.round(rect.y), w: Math.round(rect.width), h: Math.round(rect.height) } : null,
      articleRect: ar ? { x: Math.round(ar.x), y: Math.round(ar.y), w: Math.round(ar.width), h: Math.round(ar.height) } : null,
      bodyOverflow: getComputedStyle(document.body).overflow,
      buttons,
      itemCount: dlg?.querySelectorAll('button, a').length ?? 0,
    };
  });
  await page.keyboard.press('Escape');
  try {
    await dialog.waitFor({ state: 'hidden', timeout: 2500 });
  } catch {
    const close = page.locator('dialog[open] button[rel="prev"], dialog[open] button[aria-label="Close"]').first();
    if ((await close.count()) > 0) await close.click();
    await page.locator('dialog[open]').waitFor({ state: 'hidden', timeout: 3000 }).catch(() => {});
  }
  const stillOpen = await page.locator('dialog[open]').count();
  return { opened: true, loaded: true, closed: stillOpen === 0, screenshot: shot, axe, metrics };
}

async function visibleAlert(page, timeout = 7000) {
  await page.locator('[role="alert"]:visible').first().waitFor({ state: 'visible', timeout });
  return page.locator('[role="alert"]:visible').first();
}

async function captureErrorState(page, axeReports) {
  const nameInput = page.locator('input[name="name"], form input[type="text"]').first();
  await nameInput.waitFor({ state: 'visible', timeout: 5000 });
  const scanButton = await scanButtonLocator(page);
  await scanButton.waitFor({ state: 'visible', timeout: 5000 });
  let attempts = [];
  await nameInput.fill('../bad');
  await scanButton.click();
  let alert = null;
  let nativeValidationBlocked = false;
  try {
    alert = await visibleAlert(page, 4000);
    attempts.push('clicked-with-invalid-value');
  } catch {
    nativeValidationBlocked = await nameInput
      .evaluate((el) => typeof el.validity !== 'undefined' && el.validity && !el.validity.valid)
      .catch(() => false);
    attempts.push(`no-alert; nativeValidationBlocked=${nativeValidationBlocked}`);
    // Bypass native constraint validation only (the server still validates).
    await nameInput.evaluate((el) => {
      el.removeAttribute('pattern');
      el.removeAttribute('required');
    });
    await nameInput.fill('../bad');
    await scanButton.click();
    try {
      alert = await visibleAlert(page, 8000);
      attempts.push('clicked-after-removing-native-constraints');
    } catch {
      attempts.push('still-no-alert');
    }
  }
  if (!alert) {
    return {
      shown: false,
      attempts,
      nativeValidationBlocked,
      error: 'no visible [role="alert"] after submitting invalid name',
    };
  }
  await page.waitForTimeout(150);
  const text = ((await alert.textContent()) || '').replace(/\s+/g, ' ').trim();
  const geometry = await page.evaluate(() => {
    const el = document.querySelector('[role="alert"]');
    if (!el) return null;
    const r = el.getBoundingClientRect();
    const cs = getComputedStyle(el);
    const scanBtn = Array.from(document.querySelectorAll('button')).find((b) => /scan page/i.test(b.textContent || ''));
    const btnRect = scanBtn?.getBoundingClientRect();
    return {
      rect: { x: Math.round(r.x), y: Math.round(r.y), w: Math.round(r.width), h: Math.round(r.height) },
      viewport: { width: window.innerWidth, height: window.innerHeight },
      inViewport: r.top >= 0 && r.bottom <= window.innerHeight,
      scrollY: Math.round(window.scrollY),
      docHeight: document.documentElement.scrollHeight,
      scanButtonRect: btnRect ? { x: Math.round(btnRect.x), y: Math.round(btnRect.y), w: Math.round(btnRect.width), h: Math.round(btnRect.height) } : null,
      color: cs.color,
      backgroundColor: cs.backgroundColor,
      border: `${cs.borderTopWidth} ${cs.borderTopStyle} ${cs.borderTopColor}`,
      borderRadius: cs.borderRadius,
      fontSize: cs.fontSize,
      role: el.getAttribute('role'),
      alertText: (el.textContent || '').replace(/\s+/g, ' ').trim(),
    };
  });
  const shot = await screenshot(page, 'error-state.png', { fullPage: true });
  await injectAxe(page);
  const axe = await runAxe(page, 'error');
  axeReports.error = axe;
  return { shown: true, text, attempts, nativeValidationBlocked, geometry, screenshot: shot, axe };
}

async function captureOptionalSuccess(page, axeReports) {
  // Reload for a clean form before a real scan.
  await gotoApp(page);
  const scanButton = await scanButtonLocator(page);
  await scanButton.waitFor({ state: 'visible', timeout: 5000 });
  await injectAxe(page).catch(() => {});
  await scanButton.click();
  try {
    await page.getByText('Page 1 saved', { exact: false }).first().waitFor({ state: 'visible', timeout: SCAN_TIMEOUT_MS });
  } catch (err) {
    const alert = page.locator('[role="alert"]:visible').first();
    const detail = (await alert.count()) ? (await alert.textContent())?.trim() : '';
    return { shown: false, error: `success state not reached: ${err.message}${detail ? ` (alert: ${detail})` : ''}` };
  }
  await page.waitForTimeout(250);
  const shot = await screenshot(page, 'success-state.png', { fullPage: true });
  await injectAxe(page);
  const axe = await runAxe(page, 'success');
  axeReports.success = axe;
  return { shown: true, screenshot: shot, axe };
}

// ---- Main ----

const report = {
  label: LABEL,
  url: APP_URL,
  startedAt: new Date().toISOString(),
  finishedAt: null,
  playwright: PW_VERSION,
  axe: AXE_VERSION,
  browser: null,
  states: {},
  axeReports: {},
  checks: {},
  screenshots: {},
  consoleErrors: [],
  pageErrors: [],
  harnessErrors: [],
  exitReasons: [],
  topIssues: [],
  passed: false,
};

async function openContext(browser, { viewport, colorScheme, mobile = false }) {
  return browser.newContext({
    viewport,
    colorScheme,
    ...(mobile ? { isMobile: true, hasTouch: true, deviceScaleFactor: 1 } : { deviceScaleFactor: 1 }),
  });
}

async function baseReview(page, stateName, errors, axeReports, { runAxeOnState = true } = {}) {
  await gotoApp(page);
  const shot = await screenshot(page, `${stateName}.png`, { fullPage: true });
  const state = { screenshot: shot };
  await injectAxe(page);
  if (runAxeOnState) {
    const axe = await runAxe(page, stateName);
    axeReports[stateName] = axe;
    state.axe = { violationCount: axe.violationCount, seriousCount: axe.seriousCount, seriousIds: axe.seriousIds };
  }
  state.colors = await inspectTypographyAndColors(page);
  state.layout = await inspectLayout(page);
  report.states[stateName] = state;
  report.screenshots[stateName] = shot;
}

async function reviewDesktopLight(browser, errors, axeReports) {
  const ctx = await openContext(browser, { viewport: DESKTOP, colorScheme: 'light' });
  try {
    const page = await ctx.newPage();
    collectErrors(page, errors, 'desktop-light');
    await baseReview(page, 'desktop-light', errors, axeReports);
    report.checks.fonts = report.states['desktop-light'].colors.fonts;
    report.checks.colors = {
      light: report.states['desktop-light'].colors.elements,
      dark: null,
    };
    report.checks.accessibleNames = await inspectAccessibleNames(page);
    report.checks.tabOrder = await inspectTabOrder(page, 12);
    await page.evaluate(() => {
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur();
      window.scrollTo(0, 0);
    });
    try {
      report.states.dialog = await captureDialog(page, axeReports);
      report.screenshots.dialog = report.states.dialog.screenshot;
    } catch (err) {
      report.harnessErrors.push(`dialog capture failed: ${err.message}`);
      report.states.dialog = { opened: false, error: err.message };
    }
    try {
      report.states.error = await captureErrorState(page, axeReports);
      report.screenshots.error = report.states.error.screenshot || null;
    } catch (err) {
      report.harnessErrors.push(`error-state capture failed: ${err.message}`);
      report.states.error = { shown: false, error: err.message };
    }
    if (RUN_SCAN) {
      try {
        report.states.success = await captureOptionalSuccess(page, axeReports);
        report.screenshots.success = report.states.success.screenshot || null;
      } catch (err) {
        report.states.success = { shown: false, error: err.message };
      }
    } else {
      report.states.success = { skipped: true, reason: 'set REVIEW_SCAN=1 to run a real scan' };
    }
  } finally {
    await ctx.close();
  }
}

async function reviewDesktopDark(browser, errors, axeReports) {
  const ctx = await openContext(browser, { viewport: DESKTOP, colorScheme: 'dark' });
  try {
    const page = await ctx.newPage();
    collectErrors(page, errors, 'desktop-dark');
    await baseReview(page, 'desktop-dark', errors, axeReports);
    report.checks.colors.dark = report.states['desktop-dark'].colors.elements;
    const light = report.states['desktop-light'].colors;
    const dark = report.states['desktop-dark'].colors;
    report.checks.darkMode = {
      prefersDarkInDarkContext: dark.prefersDark,
      bodyBgLight: light.elements.body.backgroundColor,
      bodyBgDark: dark.elements.body.backgroundColor,
      bodyColorLight: light.elements.body.color,
      bodyColorDark: dark.elements.body.color,
      darkStylesApplied:
        light.elements.body.backgroundColor !== dark.elements.body.backgroundColor ||
        light.elements.body.color !== dark.elements.body.color,
    };
  } finally {
    await ctx.close();
  }
}

async function reviewMobile(browser, errors, axeReports) {
  for (const scheme of ['light', 'dark']) {
    const name = `mobile-${scheme}`;
    const ctx = await openContext(browser, { viewport: MOBILE, colorScheme: scheme, mobile: true });
    try {
      const page = await ctx.newPage();
      collectErrors(page, errors, name);
      await baseReview(page, name, errors, axeReports);
      if (scheme === 'light') {
        report.checks.mobileTapTargets = await inspectTapTargets(page);
        report.checks.mobileOverflow = await inspectOverflowAndNarrow(page);
      }
    } finally {
      await ctx.close();
    }
  }
}

async function reviewNarrow(browser, errors, axeReports) {
  const ctx = await openContext(browser, { viewport: NARROW, colorScheme: 'light', mobile: true });
  try {
    const page = await ctx.newPage();
    collectErrors(page, errors, 'narrow-320');
    await gotoApp(page);
    const shot = await screenshot(page, 'narrow-320.png', { fullPage: true });
    const narrow = await inspectOverflowAndNarrow(page);
    await injectAxe(page);
    const axe = await runAxe(page, 'narrow-320');
    axeReports['narrow-320'] = axe;
    report.states['narrow-320'] = { screenshot: shot, narrow, axe: { violationCount: axe.violationCount, seriousCount: axe.seriousCount, seriousIds: axe.seriousIds } };
    report.screenshots['narrow-320'] = shot;
    report.checks.narrow = narrow;
  } finally {
    await ctx.close();
  }
}

function buildExitReasons() {
  const reasons = [];
  for (const [state, axe] of Object.entries(report.axeReports)) {
    if (!axe) continue;
    if (axe.seriousCount > 0) {
      reasons.push(
        `axe ${state}: ${axe.seriousCount} serious/critical violation(s): ${axe.seriousIds.join(', ')}`,
      );
    }
  }
  const narrow = report.checks.narrow;
  if (narrow) {
    if (narrow.overflow) {
      reasons.push(`horizontal overflow at 320px: scrollWidth ${narrow.scrollWidth} > innerWidth ${narrow.viewport.width}`);
    }
    if (narrow.hiddenControls.length > 0) {
      reasons.push(`hidden form controls at 320px: ${narrow.hiddenControls.map((c) => `${c.tag}[${c.nameAttr || c.id || '?'}]`).join(', ')}`);
    }
    if (narrow.outsideControls.length > 0) {
      reasons.push(`controls outside viewport at 320px: ${narrow.outsideControls.length}`);
    }
    if (narrow.primary && (narrow.primary.clippedByScroll || narrow.primary.textClippedHorizontally)) {
      reasons.push(`primary button text clipped at 320px: "${narrow.primary.label}"`);
    }
    if (narrow.primary && !narrow.primary.insideViewportHorizontally) {
      reasons.push('primary button extends outside viewport at 320px');
    }
    if (narrow.overlaps.length > 0) {
      reasons.push(`overlapping controls at 320px: ${narrow.overlaps.length} pair(s)`);
    }
  } else {
    reasons.push('narrow 320px check did not run');
  }
  const names = report.checks.accessibleNames;
  if (!names) {
    reasons.push('accessible name check did not run');
  } else if (names.unnamed.length > 0) {
    reasons.push(`${names.unnamed.length} control(s) without accessible name`);
  }
  for (const message of report.consoleErrors) reasons.push(`console error: ${message}`);
  for (const message of report.pageErrors) reasons.push(`page error: ${message}`);
  for (const message of report.harnessErrors) reasons.push(`harness: ${message}`);
  return reasons;
}

function buildTopIssues() {
  const issues = [];
  const impactRank = { critical: 0, serious: 1, moderate: 2, minor: 3 };
  const axeAll = Object.values(report.axeReports)
    .filter(Boolean)
    .flatMap((a) => a.violations.map((v) => ({ state: a.state, ...v })));
  const seen = new Map();
  for (const v of axeAll) {
    const key = v.id;
    if (!seen.has(key)) seen.set(key, { ...v, states: [v.state], maxNodes: v.nodes });
    else {
      const entry = seen.get(key);
      entry.states.push(v.state);
      entry.maxNodes = Math.max(entry.maxNodes, v.nodes);
    }
  }
  const sortedAxe = [...seen.values()].sort(
    (a, b) => (impactRank[a.impact] ?? 9) - (impactRank[b.impact] ?? 9) || b.maxNodes - a.maxNodes,
  );
  for (const v of sortedAxe.slice(0, 10)) {
    issues.push(
      `axe ${v.impact || 'unknown'} · ${v.id}: ${v.help} — ${v.maxNodes} node(s) [${[...new Set(v.states)].join(', ')}]`,
    );
  }
  const names = report.checks.accessibleNames;
  if (names?.unnamed.length) {
    for (const u of names.unnamed.slice(0, 6)) {
      issues.push(`unnamed control: <${u.tag}${u.type ? ` type="${u.type}"` : ''} name="${u.nameAttr || ''}" id="${u.id || ''}">`);
    }
  }
  const narrow = report.checks.narrow;
  if (narrow) {
    if (narrow.overflow) issues.push(`320px horizontal overflow: scrollWidth ${narrow.scrollWidth} vs viewport ${narrow.viewport.width}`);
    if (narrow.hiddenControls.length) issues.push(`320px hidden controls: ${narrow.hiddenControls.length}`);
    if (narrow.primary && (narrow.primary.clippedByScroll || narrow.primary.textClippedHorizontally)) {
      issues.push(`320px primary button clipped: "${narrow.primary.label}" (scrollW ${narrow.primary.scrollWidth} / clientW ${narrow.primary.clientWidth})`);
    }
  }
  const taps = report.checks.mobileTapTargets;
  if (taps && taps.below40Count > 0) {
    issues.push(
      `mobile tap targets <40px: ${taps.below40Count}/${taps.totalVisible} — ${taps.below40.slice(0, 6).map((t) => `${t.tag}${t.type ? `[${t.type}]` : ''} ${t.effectiveWidth}x${t.effectiveHeight}`).join(', ')}`,
    );
  }
  const dm = report.checks.darkMode;
  if (dm && !dm.darkStylesApplied) {
    issues.push('dark mode: prefers-color-scheme dark renders identical body colors to light (no dark styles detected)');
  }
  const tab = report.checks.tabOrder;
  if (tab && tab.stepsWithoutIndicator > 0) {
    issues.push(`focus indicator: ${tab.stepsWithoutIndicator}/${tab.sequence.filter((s) => s && !s.isBody).length} tab stops without visible outline or box-shadow`);
  }
  for (const e of report.harnessErrors) issues.push(`harness: ${e}`);
  return issues;
}

async function main() {
  mkdirSync(REVIEW_DIR, { recursive: true });
  ensureBrowserLibs();
  const errors = { console: [], page: [] };
  const axeReports = report.axeReports;
  let browser;
  try {
    browser = await chromium.launch({ headless: true });
  } catch (err) {
    report.harnessErrors.push(`browser launch failed: ${err.message}`);
    return;
  }
  report.browser = { version: browser.version(), headless: true };
  try {
    await reviewDesktopLight(browser, errors, axeReports);
    await reviewDesktopDark(browser, errors, axeReports);
    await reviewMobile(browser, errors, axeReports);
    await reviewNarrow(browser, errors, axeReports);
  } catch (err) {
    report.harnessErrors.push(`review aborted: ${err.message}`);
  } finally {
    await browser.close().catch(() => {});
  }
  report.consoleErrors = errors.console;
  report.pageErrors = errors.page;
  report.finishedAt = new Date().toISOString();
  report.exitReasons = buildExitReasons();
  report.topIssues = buildTopIssues();
  report.passed = report.exitReasons.length === 0;
}

await main();
const reportPath = path.join(REVIEW_DIR, 'report.json');
writeFileSync(reportPath, JSON.stringify(report, null, 2));

console.log(`Scanbox UI review [${LABEL}] against ${APP_URL}`);
console.log(`Result: ${report.passed ? 'PASS' : 'FAIL'} — ${report.exitReasons.length} blocking issue(s)`);
for (const reason of report.exitReasons) console.log(`  ✗ ${reason}`);
console.log('\nTop issues:');
if (report.topIssues.length === 0) console.log('  (none)');
for (const issue of report.topIssues) console.log(`  • ${issue}`);
console.log('\nAxe per state:');
for (const [state, axe] of Object.entries(report.axeReports)) {
  if (!axe) continue;
  console.log(`  ${state}: ${axe.violationCount} rule(s), ${axe.nodeCount} node(s), ${axe.seriousCount} serious/critical`);
}
console.log('\nScreenshots:');
for (const [state, file] of Object.entries(report.screenshots)) {
  if (file) console.log(`  ${state}: ${file}`);
}
console.log(`\nReport JSON: ${reportPath}`);
process.exitCode = report.passed ? 0 : 1;
