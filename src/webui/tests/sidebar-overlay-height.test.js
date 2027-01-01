"use strict";

// The right sidebar (#artifact-pane) as Focus overlay.
//
// Box: on a desktop viewport the overlay pane is 92vh tall (inset 4vh 5vw,
// centred). That was already true on main from the inset stretch of a fixed,
// height:auto box (CSS 2.1 §10.6.4: 100vh - 4vh - 4vh = 92vh); the rule now
// also states the height explicitly (same box) so it cannot depend on content.
//
// Content area: the Focus overlay's own height floor for the artifact paper,
// `.artifact-pane.mode-overlay .artifact-paper { min-height: calc(92vh - 7rem) }`,
// was dead on main: the later, higher-specificity
// `.artifact-pane.mode-overlay #side-artifacts .artifact-paper { min-height: 0 }`
// rule (written for the docked tab) also matched mode-overlay and reset the
// floor to 0. The fix splits that rule by mode and corrects the stale floor
// (7rem predates the tab strip and overflows the pane by ~8px; 8rem fits).
// Dock mode (100vh grid column, resizable) and the narrow/mobile overlay
// (full-height 100dvh, hidden resize handle) stay as they were.

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

// Desktop-size viewports: default GUI window 1248x936 plus common sizes.
const DESKTOP_VIEWPORTS = [
  { width: 1248, height: 936, label: "default window" },
  { width: 1440, height: 900, label: "laptop" },
  { width: 1920, height: 1080, label: "desktop" },
  { width: 1024, height: 768, label: "small desktop" },
];
const NARROW_WIDTH = 840;
const ROOT_FONT_PX = 16; // no font-size on html/body in app.css

// Space the overlay chrome takes above the artifact paper, from the CSS values:
// header (actions 2.25rem + tab row ~1.875rem + gap 0.35rem + head padding
// 0.15rem = 4.625rem) + pane padding/border (0.85 + 1rem + 2px = 1.85rem + 2px)
// + pane gap 0.55rem + paper margin-top 0.35rem.
const PAPER_CHROME_REM = 4.625 + 1.85 + 0.55 + 0.35; // 7.375rem
const PAPER_CHROME_PX = 2; // pane top + bottom border

// --- Minimal CSS reader: rules with their media context, in source order -----

function stripComments(text) {
  return text.replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, " "));
}

function splitSelectorList(head) {
  const parts = [];
  let depth = 0;
  let cur = "";
  for (const ch of head) {
    if (ch === "(") depth++;
    else if (ch === ")") depth--;
    if (ch === "," && depth === 0) {
      parts.push(cur.trim());
      cur = "";
    } else {
      cur += ch;
    }
  }
  parts.push(cur.trim());
  return parts.filter(Boolean);
}

function parseRules(text, { narrow = false } = {}) {
  const out = [];
  let i = 0;
  const n = text.length;
  let line = 1;
  while (i < n) {
    let j = i;
    while (j < n && text[j] !== "{" && text[j] !== "}") {
      if (text[j] === "\n") line++;
      j++;
    }
    if (j >= n) break;
    if (text[j] === "}") { i = j + 1; continue; }
    const head = text.slice(i, j).trim().replace(/\s+/g, " ");
    const startLine = line;
    let k = j + 1;
    let depth = 1;
    while (k < n && depth > 0) {
      if (text[k] === "{") depth++;
      else if (text[k] === "}") depth--;
      if (text[k] === "\n") line++;
      k++;
    }
    const body = text.slice(j + 1, k - 1);
    if (head.startsWith("@media")) {
      const query = head.replace(/^@media\s*/, "");
      out.push(...parseRules(body, { narrow: /max-width:\s*840px/.test(query) }));
    } else if (!head.startsWith("@")) {
      const decls = {};
      body.split(";").forEach((chunk) => {
        const at = chunk.indexOf(":");
        if (at < 0) return;
        const prop = chunk.slice(0, at).trim().toLowerCase();
        const value = chunk.slice(at + 1).trim();
        if (prop) decls[prop] = value;
      });
      for (const selector of splitSelectorList(head)) {
        out.push({ selector, decls, line: startLine, narrow });
      }
    }
    i = k;
  }
  return out;
}

const rules = parseRules(stripComments(css));

function specificity(selector) {
  const ids = (selector.match(/#[A-Za-z0-9_-]+/g) || []).length;
  const classes = (selector.match(/\.[A-Za-z0-9_-]+/g) || []).length;
  const tags = (selector.match(/(?:^|[\s>+~])[a-zA-Z][A-Za-z0-9-]*/g) || []).length;
  return ids * 100 + classes * 10 + tags;
}

// Effective value of `prop` for an element in the given mode whose matching
// rules are `selectors`: highest specificity wins, later source order breaks a
// tie (the CSS cascade). `narrow` restricts to rules inside/outside the
// max-width: 840px block. Returns { value, selector, spec } or null.
function effective(prop, selectors, { narrow = false } = {}) {
  let winner = null;
  rules.forEach((rule, order) => {
    if (rule.narrow !== narrow) return;
    if (!selectors.includes(rule.selector)) return;
    if (!(prop in rule.decls)) return;
    const spec = specificity(rule.selector);
    if (!winner || spec > winner.spec || (spec === winner.spec && order > winner.order)) {
      winner = { value: rule.decls[prop], selector: rule.selector, spec, order };
    }
  });
  return winner;
}

function expandBoxShorthand(value, props) {
  const parts = value.trim().split(/\s+/);
  const t = parts[0];
  const r = parts[1] === undefined ? t : parts[1];
  const b = parts[2] === undefined ? t : parts[2];
  const l = parts[3] === undefined ? r : parts[3];
  return { [props[0]]: t, [props[1]]: r, [props[2]]: b, [props[3]]: l };
}

// Merge the base .artifact-pane rule with the desktop overlay rule (the only
// two rules that shape the overlay pane's box) in cascade order.
function overlayPaneStyle() {
  const base = rules.filter((r) => !r.narrow && r.selector === ".artifact-pane");
  assert.equal(base.length, 1, "expected one base .artifact-pane rule");
  const overlay = rules.filter((r) => !r.narrow && r.selector === ".artifact-pane.mode-overlay");
  assert.equal(overlay.length, 1, "expected one desktop .artifact-pane.mode-overlay rule");
  assert.ok(specificity(".artifact-pane.mode-overlay") > specificity(".artifact-pane"), "overlay rule must outrank the base rule");
  const merged = {};
  for (const prop of Object.keys(base[0].decls)) {
    if (prop === "inset") Object.assign(merged, expandBoxShorthand(base[0].decls.inset, ["top", "right", "bottom", "left"]));
    else merged[prop] = base[0].decls[prop];
  }
  for (const [prop, value] of Object.entries(overlay[0].decls)) {
    if (prop === "inset") Object.assign(merged, expandBoxShorthand(value, ["top", "right", "bottom", "left"]));
    else merged[prop] = value;
  }
  return { style: merged, baseLine: base[0].line, overlayLine: overlay[0].line, overlayDecls: overlay[0].decls };
}

function vh(value) {
  const m = /^(-?\d+(?:\.\d+)?)vh$/.exec(String(value).trim());
  return m ? Number(m[1]) : null;
}

function vw(value) {
  const m = /^(-?\d+(?:\.\d+)?)vw$/.exec(String(value).trim());
  return m ? Number(m[1]) : null;
}

// `calc(92vh - 8rem)` -> { baseVh: 92, subtractRem: 8 } for px at a viewport.
function calcVhRem(value) {
  const m = /^calc\(\s*(-?\d+(?:\.\d+)?)vh\s*-\s*(-?\d+(?:\.\d+)?)rem\s*\)$/.exec(String(value).trim());
  if (!m) return null;
  return { baseVh: Number(m[1]), subtractRem: Number(m[2]) };
}

// Lay out the overlay box like the browser would: fixed box with top/bottom
// insets. A definite height wins (bottom is then over-constrained and ignored);
// with height:auto the inset stretch fills the viewport minus the insets
// (CSS 2.1 §10.6.4: 100vh - 4vh - 4vh = 92vh).
function overlayBox(style, viewport) {
  const top = vh(style.top);
  const bottom = vh(style.bottom);
  const left = vw(style.left);
  const right = vw(style.right);
  assert.ok(top !== null && bottom !== null, `top/bottom must be viewport-relative, got ${style.top}/${style.bottom}`);
  assert.ok(left !== null && right !== null, `left/right must be viewport-relative, got ${style.left}/${style.right}`);
  const topPx = (viewport.height * top) / 100;
  const bottomInsetPx = (viewport.height * bottom) / 100;
  const leftPx = (viewport.width * left) / 100;
  const rightInsetPx = (viewport.width * right) / 100;
  let heightPx;
  const heightVh = vh(style.height);
  if (heightVh !== null) {
    heightPx = (viewport.height * heightVh) / 100;
  } else {
    assert.equal(style.height, "auto", `unexpected overlay height: ${style.height}`);
    heightPx = viewport.height - topPx - bottomInsetPx;
  }
  let widthPx;
  const widthVw = vw(style.width);
  if (widthVw !== null) widthPx = (viewport.width * widthVw) / 100;
  else {
    assert.equal(style.width, "auto", `unexpected overlay width: ${style.width}`);
    widthPx = viewport.width - leftPx - rightInsetPx;
  }
  return {
    topPx,
    bottomGapPx: viewport.height - topPx - heightPx,
    heightPx,
    leftPx,
    rightGapPx: viewport.width - leftPx - widthPx,
    widthPx,
    top, bottom, left, right,
  };
}

test("the Focus overlay pane box is ~92vh, centred in the desktop viewport", () => {
  const { style, overlayDecls } = overlayPaneStyle();
  assert.equal(style.position, "fixed");
  assert.equal(style.top, "4vh");
  assert.equal(style.bottom, "4vh");
  assert.equal(style.left, "5vw");
  assert.equal(style.right, "5vw");
  assert.equal(style["min-height"], "0", "the base rule's 100vh floor is reset in the overlay");
  assert.equal(style["max-height"], "none");
  assert.equal(style.width, "auto");
  assert.match(overlayDecls.border, /1px solid var\(--line\)/);
  assert.match(overlayDecls["box-shadow"], /0 18px 48px/);
  // The height is either stated (92vh) or, as on main, left to the inset
  // stretch; either way the laid-out box below must be 92vh.
  const heightToken = overlayDecls.height;
  if (heightToken !== "auto") {
    assert.equal(heightToken, "92vh", "a stated overlay height must be 92vh");
  }

  for (const viewport of DESKTOP_VIEWPORTS) {
    const box = overlayBox(style, viewport);
    assert.ok(box.heightPx >= 0.8 * viewport.height, `${viewport.label}: overlay ${box.heightPx}px must be at least 80% of ${viewport.height}px`);
    assert.ok(Math.abs(box.heightPx - 0.92 * viewport.height) < 0.01, `${viewport.label}: overlay must be ~92vh`);
    assert.ok(Math.abs(box.topPx - box.bottomGapPx) < 0.01, `${viewport.label}: overlay must be centred vertically (top ${box.topPx} vs bottom ${box.bottomGapPx})`);
    assert.ok(Math.abs(box.leftPx - box.rightGapPx) < 0.01, `${viewport.label}: overlay must be centred horizontally (left ${box.leftPx} vs right ${box.rightGapPx})`);
    assert.ok(box.widthPx >= 0.8 * viewport.width, `${viewport.label}: overlay ${box.widthPx}px must be at least 80% of ${viewport.width}px`);
  }
});

test("the artifact content area keeps its own height floor in the Focus overlay", () => {
  // Effective min-height of .artifact-paper inside the overlay, resolved through
  // the cascade of the rules that match an .artifact-pane.mode-overlay element:
  // base, the overlay rule, and the #side-artifacts overlay rule.
  const selectors = [
    ".artifact-paper",
    ".artifact-pane.mode-overlay .artifact-paper",
    ".artifact-pane.mode-overlay #side-artifacts .artifact-paper",
  ];
  const floor = effective("min-height", selectors);
  assert.ok(floor, "missing min-height for .artifact-paper");
  // Regression guard: on main the later, higher-specificity #side-artifacts rule
  // listed mode-overlay too and reset this floor to 0.
  const parsed = calcVhRem(floor.value);
  assert.ok(parsed, `overlay paper floor must be a vh-based floor, got "${floor.value}" (${floor.selector})`);

  for (const viewport of DESKTOP_VIEWPORTS) {
    const floorPx = (viewport.height * parsed.baseVh) / 100 - parsed.subtractRem * ROOT_FONT_PX;
    // A real floor: the content area keeps most of the viewport height (the
    // pane itself is 92vh; the chrome above the paper takes ~7.4rem).
    assert.ok(floorPx >= 0.7 * viewport.height, `${viewport.label}: paper floor ${floorPx}px must be at least 70% of ${viewport.height}px`);
    // It must fit under the overlay chrome, so the paper cannot overflow the pane.
    const paneHeightPx = 0.92 * viewport.height;
    const availablePx = paneHeightPx - PAPER_CHROME_REM * ROOT_FONT_PX - PAPER_CHROME_PX;
    assert.ok(availablePx > 0, `${viewport.label}: no room left for the paper (${availablePx}px)`);
    assert.ok(floorPx <= availablePx + 0.01, `${viewport.label}: paper floor ${floorPx}px must fit in the ${availablePx}px left under the overlay chrome`);
    // With flex: 1 1 auto the paper fills the space under the chrome.
    assert.ok(availablePx >= 0.7 * viewport.height, `${viewport.label}: filled paper ${availablePx}px must keep most of the viewport height`);
  }

  // The paper still grows: flex 1 1 auto on the paper and on its .side-panel, so
  // the content area fills the definite 92vh pane for every tab.
  const paperFlex = effective("flex", selectors);
  assert.match(paperFlex.value, /^1\s+1\s+auto$/);
  const sidePanel = rules.filter((r) => r.selector === ".side-panel");
  assert.equal(sidePanel.length, 1, "expected one .side-panel rule");
  assert.match(sidePanel[0].decls.flex, /^1\s+1\s+auto$/);
  assert.equal(sidePanel[0].decls["min-height"], "0");
  assert.equal(sidePanel[0].decls.display, "flex");
  assert.equal(sidePanel[0].decls["flex-direction"], "column");
  assert.equal(effective("display", [".artifact-pane"]).value, "flex");
  assert.equal(effective("flex-direction", [".artifact-pane"]).value, "column");
  // The iframe and empty state fill the paper.
  assert.match(effective("flex", [".artifact-frame"]).value, /^1\s+1\s+auto$/);
  assert.match(effective("flex", [".artifact-empty"]).value, /^1\s+1\s+auto$/);
  // The justified overlay paper floor is compact enough for the dock too: in
  // dock the paper keeps flex 1 1 auto with min-height 0.
  assert.match(effective("flex", [".artifact-pane.mode-dock #side-artifacts .artifact-paper"]).value, /^1\s+1\s+auto$/);
  assert.equal(effective("min-height", [".artifact-pane.mode-dock #side-artifacts .artifact-paper"]).value, "0");

  // Backdrop sits under the pane.
  const backdrop = rules.filter((r) => !r.narrow && r.selector === ".artifact-backdrop")[0];
  assert.ok(backdrop, "missing .artifact-backdrop rule");
  assert.equal(backdrop.decls.position, "fixed");
  assert.equal(backdrop.decls.inset, "0");
  const paneZ = Number(overlayPaneStyle().overlayDecls["z-index"]);
  const backdropZ = Number(backdrop.decls["z-index"]);
  assert.ok(paneZ > backdropZ, `pane z-index ${paneZ} must sit above the backdrop ${backdropZ}`);
});

test("counter-case: dock mode keeps its 100vh grid column and resize handle", () => {
  const base = rules.filter((r) => !r.narrow && r.selector === ".artifact-pane")[0].decls;
  assert.equal(base.position, "sticky");
  assert.equal(base.top, "0");
  assert.equal(base["align-self"], "start");
  assert.equal(base.width, "100%");
  assert.equal(base["min-height"], "100vh");
  assert.equal(base["max-height"], "100vh");
  // No desktop-only .artifact-pane.mode-dock rule (it would change dock mode);
  // the dock rule exists only inside the narrow media query.
  const dockRules = rules.filter((r) => r.selector === ".artifact-pane.mode-dock");
  assert.equal(dockRules.filter((r) => !r.narrow).length, 0);
  assert.equal(dockRules.filter((r) => r.narrow).length, 1);
  // Dock keeps the 3-column shell grid and the paper's 100vh-based min-height
  // declaration (the #side-artifacts dock rule supplies the effective layout).
  assert.match(effective("grid-template-columns", [".shell.artifact-open:not(.artifact-overlay)"]).value, /var\(--artifact-width\)/);
  assert.equal(effective("min-height", [".artifact-pane.mode-dock .artifact-paper"]).value, "calc(100vh - var(--paper-top) - 4.25rem)");
  // Resize handle: hidden only in overlay, present in dock.
  assert.equal(effective("display", [".artifact-pane.mode-overlay .artifact-resize"]).value, "none");
  const resize = rules.filter((r) => r.selector === ".artifact-resize")[0].decls;
  assert.equal(resize.position, "absolute");
  assert.equal(resize.cursor, "col-resize");
});

test("counter-case: narrow mode keeps the full-height overlay and drawer", () => {
  const narrowOverlay = [".artifact-pane.mode-overlay"];
  assert.equal(effective("position", narrowOverlay, { narrow: true }).value, "fixed");
  assert.equal(effective("inset", narrowOverlay, { narrow: true }).value, "0");
  assert.equal(effective("height", narrowOverlay, { narrow: true }).value, "100dvh");
  assert.equal(effective("max-height", narrowOverlay, { narrow: true }).value, "100dvh");
  assert.equal(effective("min-height", narrowOverlay, { narrow: true }).value, "0");
  assert.equal(effective("border", narrowOverlay, { narrow: true }).value, "0");
  assert.equal(effective("box-shadow", narrowOverlay, { narrow: true }).value, "none");
  assert.equal(effective("overflow", narrowOverlay, { narrow: true }).value, "hidden");
  // Narrow dock is a right-hand drawer.
  assert.equal(effective("width", [".artifact-pane.mode-dock"], { narrow: true }).value, "80vw");
  assert.equal(effective("height", [".artifact-pane.mode-dock"], { narrow: true }).value, "100dvh");
  assert.equal(effective("right", [".artifact-pane.mode-dock"], { narrow: true }).value, "0");
  // Resize handles are hidden on narrow screens.
  assert.equal(effective("display", [".artifact-resize"], { narrow: true }).value, "none");
  assert.equal(effective("display", [".nav-resize"], { narrow: true }).value, "none");
  // The narrow paper drops margin/border and grows.
  assert.equal(effective("border", [".artifact-pane.mode-overlay .artifact-paper"], { narrow: true }).value, "0");
  assert.equal(effective("min-height", [".artifact-pane.mode-overlay .artifact-paper"], { narrow: true }).value, "0");
  // The narrow media query is narrow-only: its query must not match a desktop width.
  assert.ok(/@media \(max-width: 840px\)/.test(css), "narrow media query must be max-width: 840px");
  for (const viewport of DESKTOP_VIEWPORTS) {
    assert.ok(viewport.width > NARROW_WIDTH, `${viewport.label} must be desktop-sized`);
  }
});

// --- Class toggling in syncArtifactModeUI / setArtifactMode / open/close -----

function section(start, end) {
  const a = app.indexOf(start);
  const b = app.indexOf(end, a);
  assert.ok(a >= 0 && b > a, `missing app section: ${start}`);
  return app.slice(a, b);
}

const modeCode = [
  section("  function saveArtifactMode(", "  var filePreviewTitle = document.getElementById"),
  section("  function closeArtifactPane(", "  function loadArtifactsList("),
].join("\n");

function makeModeHarness({ narrow = false, savedMode = "dock", open = false } = {}) {
  function el(initialHidden) {
    const classes = new Set();
    return {
      hidden: !!initialHidden,
      attrs: {},
      classList: {
        toggle(name, on) {
          if (on === undefined ? !classes.has(name) : on) classes.add(name);
          else classes.delete(name);
        },
        add(name) { classes.add(name); },
        remove(name) { classes.delete(name); },
        contains(name) { return classes.has(name); },
      },
      setAttribute(name, value) { this.attrs[name] = value; },
      contains() { return false; },
      classes,
    };
  }
  const artifactPane = el(!open);
  const artifactBackdrop = el(true);
  const artifactModeDock = el(true);
  const artifactModeOverlay = el(false);
  const sidebarToggle = el(false);
  const shellEl = el(false);
  const store = {};
  const sandbox = {
    artifactPane,
    artifactBackdrop,
    artifactModeDock,
    artifactModeOverlay,
    sidebarToggle,
    shellEl,
    artifactViewMode: savedMode,
    STORAGE_ARTIFACT_MODE: "keimling.artifact_mode",
    composerNarrow: { matches: !!narrow },
    localStorage: {
      getItem: (k) => (k in store ? store[k] : null),
      setItem: (k, v) => { store[k] = String(v); },
    },
    syncMobileBar() {},
    persistSidebarLayout() {},
    document: { fullscreenElement: null, webkitFullscreenElement: null },
  };
  vm.createContext(sandbox);
  vm.runInContext(modeCode, sandbox);
  return { sandbox, artifactPane, artifactBackdrop, artifactModeDock, artifactModeOverlay, sidebarToggle, shellEl, store };
}

test("Focus button puts the pane in mode-overlay and shows the backdrop; Dock reverses it", () => {
  const h = makeModeHarness({ open: true });
  h.sandbox.openArtifactPane();
  // Dock (default): pane docked in the shell grid, no backdrop.
  assert.ok(h.artifactPane.classes.has("mode-dock"));
  assert.ok(!h.artifactPane.classes.has("mode-overlay"));
  assert.ok(h.shellEl.classes.has("artifact-open"));
  assert.ok(!h.shellEl.classes.has("artifact-overlay"));
  assert.equal(h.artifactBackdrop.hidden, true);
  assert.equal(h.artifactModeDock.hidden, true);
  assert.equal(h.artifactModeOverlay.hidden, false);

  // #artifact-mode-overlay click -> setArtifactMode("overlay").
  h.sandbox.setArtifactMode("overlay");
  assert.ok(h.artifactPane.classes.has("mode-overlay"), "overlay class must be set");
  assert.ok(!h.artifactPane.classes.has("mode-dock"), "dock class must be removed");
  assert.equal(h.artifactPane.hidden, false);
  assert.ok(h.shellEl.classes.has("artifact-overlay"));
  assert.ok(!h.shellEl.classes.has("artifact-open"));
  assert.equal(h.artifactBackdrop.hidden, false, "backdrop must be visible in overlay mode");
  assert.equal(h.artifactModeDock.hidden, false, "Dock button appears in overlay mode");
  assert.equal(h.artifactModeOverlay.hidden, true, "Focus button hides in overlay mode");
  assert.equal(h.store["keimling.artifact_mode"], "overlay");

  // #artifact-mode-dock click -> back to dock.
  h.sandbox.setArtifactMode("dock");
  assert.ok(h.artifactPane.classes.has("mode-dock"));
  assert.ok(!h.artifactPane.classes.has("mode-overlay"));
  assert.ok(h.shellEl.classes.has("artifact-open"));
  assert.ok(!h.shellEl.classes.has("artifact-overlay"));
  assert.equal(h.artifactBackdrop.hidden, true);
  assert.equal(h.store["keimling.artifact_mode"], "dock");
});

test("counter-case: narrow mode shows the backdrop for dock too and keeps the overlay classes", () => {
  const h = makeModeHarness({ narrow: true, open: true });
  h.sandbox.openArtifactPane();
  assert.ok(h.artifactPane.classes.has("mode-dock"));
  assert.ok(!h.shellEl.classes.has("artifact-open"), "narrow dock is a drawer, not a grid column");
  assert.equal(h.artifactBackdrop.hidden, false, "narrow dock drawer also needs the backdrop");
  h.sandbox.setArtifactMode("overlay");
  assert.ok(h.artifactPane.classes.has("mode-overlay"));
  assert.ok(h.shellEl.classes.has("artifact-overlay"));
  assert.equal(h.artifactBackdrop.hidden, false);
});

test("closing the pane clears the overlay/dock shell state and hides the backdrop", () => {
  const h = makeModeHarness({ open: true });
  h.sandbox.setArtifactMode("overlay");
  h.sandbox.closeArtifactPane({ silent: true });
  assert.equal(h.artifactPane.hidden, true);
  assert.equal(h.artifactBackdrop.hidden, true);
  assert.ok(!h.shellEl.classes.has("artifact-overlay"));
  assert.ok(!h.shellEl.classes.has("artifact-open"));
  assert.equal(h.sandbox.artifactViewMode, "overlay", "closing keeps the chosen mode for the next open");
});

test("markup keeps the sidebar entry, backdrop, pane, Focus button and every tab", () => {
  assert.match(html, /id="artifact-backdrop"[^>]*class="artifact-backdrop"[^>]*hidden/);
  assert.match(html, /<aside id="artifact-pane" class="artifact-pane mode-dock" hidden>/);
  assert.match(html, /id="artifact-mode-overlay"[^>]*title="Focus overlay"/);
  assert.match(html, /id="artifact-mode-dock"[^>]*hidden/);
  assert.match(html, /id="sidebar-toggle"[^>]*aria-controls="artifact-pane"/);
  const tabs = [...html.matchAll(/data-side="([a-z]+)"/g)].map((m) => m[1]);
  for (const tab of ["now", "timings", "agents", "escalations", "gateways", "artifacts", "files", "context", "connections", "instructions", "chapters"]) {
    assert.ok(tabs.includes(tab), `missing sidebar tab ${tab}`);
  }
  // Every tab lives inside the one overlay pane.
  const paneStart = html.indexOf('<aside id="artifact-pane"');
  const paneEnd = html.indexOf("</aside>", paneStart);
  for (const tab of ["now", "timings", "agents", "escalations", "gateways", "artifacts", "files", "context", "connections", "instructions", "chapters"]) {
    const at = html.indexOf(`data-side="${tab}"`, paneStart);
    assert.ok(at > paneStart && at < paneEnd, `tab ${tab} must be inside #artifact-pane`);
  }
});
