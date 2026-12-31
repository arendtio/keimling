"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");

const app = fs.readFileSync(path.join(__dirname, "../assets/app.js"), "utf8");
const html = fs.readFileSync(path.join(__dirname, "../index.html"), "utf8");
const css = fs.readFileSync(path.join(__dirname, "../assets/app.css"), "utf8");

const ROOT_FONT_PX = 16; // no font-size on html/body in app.css

function rule(selector) {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const m = css.match(new RegExp("(?:^|\\n)" + escaped + "\\s*\\{([^}]*)\\}"));
  assert.ok(m, `missing CSS rule: ${selector}`);
  return m[1];
}

function requireValue(value, message) {
  assert.ok(Number.isFinite(value), message);
  return value;
}

function rem(cssBlock, pattern, label) {
  const m = cssBlock.match(pattern);
  assert.ok(m, `missing ${label} in CSS`);
  return Number(m[1]) * ROOT_FONT_PX;
}

function numberFrom(code, pattern, label) {
  const m = code.match(pattern);
  assert.ok(m, `missing ${label} in app.js`);
  return Number(m[1]);
}

// Layout inputs read straight from the stylesheet so the math below follows the CSS.
const sidebarDefault = requireValue(
  Number((css.match(/--sidebar-default:\s*(\d+)px;/) || [])[1]),
  "--sidebar-default must be a px value"
);
const sidebarRule = rule(".sidebar");
const sidebarTopRule = rule(".sidebar-top");
const brandSidebarRule = rule(".brand-sidebar");
const sidebarLogoRule = rule(".brand-sidebar .brand-mark");
const logoBtnRule = rule("button.brand-logo-btn");

const sidebarPadX = rem(sidebarRule, /padding:\s*[\d.]+rem\s+([\d.]+)rem;/, ".sidebar padding");
const sidebarTopPadX = rem(sidebarTopRule, /padding:\s*[\d.]+rem\s+([\d.]+)rem;/, ".sidebar-top padding");
const capRem = Number(
  (sidebarLogoRule.match(/max-width:\s*calc\(var\(--sidebar-default\)\s*-\s*([\d.]+)rem\);/) || [])[1]
);
const logoCap = requireValue(sidebarDefault - capRem * ROOT_FONT_PX, "logo max-width cap");

// NAV_WIDTH_MIN / NAV_WIDTH_MAX_RATIO / CHAT_MIN_PX mirror the resize clamp in app.js.
const NAV_WIDTH_MIN = numberFrom(app, /var NAV_WIDTH_MIN = (\d+);/, "NAV_WIDTH_MIN");
const NAV_WIDTH_MAX_RATIO = numberFrom(app, /var NAV_WIDTH_MAX_RATIO = ([\d.]+);/, "NAV_WIDTH_MAX_RATIO");
const CHAT_MIN_PX = numberFrom(app, /var CHAT_MIN_PX = (\d+);/, "CHAT_MIN_PX");

function navMaxPx(viewport) {
  const room = Math.floor(viewport - CHAT_MIN_PX);
  const ratio = Math.floor(viewport * NAV_WIDTH_MAX_RATIO);
  const max = Math.min(ratio, room);
  return max < 0 ? 0 : max;
}

function clampNavWidth(px, viewport) {
  const max = navMaxPx(viewport);
  if (max < NAV_WIDTH_MIN) {
    if (px < 0) return 0;
    if (px > max) return max;
    return Math.round(px);
  }
  if (px < NAV_WIDTH_MIN) return NAV_WIDTH_MIN;
  if (px > max) return max;
  return Math.round(px);
}

// Model the logo box inside the sidebar content area (sidebar padding + sidebar-top padding).
function logoLayout(sidebarWidth) {
  const inset = sidebarPadX + sidebarTopPadX;
  const content = sidebarWidth - 2 * inset;
  const width = Math.min(content, logoCap);
  const centered = /margin-inline:\s*auto;/.test(sidebarLogoRule) ||
    (/margin-left:\s*auto;/.test(sidebarLogoRule) && /margin-right:\s*auto;/.test(sidebarLogoRule));
  const left = inset + (centered ? (content - width) / 2 : 0);
  return {
    content,
    width,
    left,
    right: left + width,
    center: left + width / 2,
    contentCenter: inset + content / 2,
  };
}

function assertCentered(sidebarWidth, label) {
  const layout = logoLayout(sidebarWidth);
  assert.ok(layout.content > 0, `${label}: content area ${layout.content} must stay positive`);
  assert.ok(layout.width > 0, `${label}: logo width ${layout.width} must stay positive`);
  assert.ok(layout.width <= layout.content + 1e-9, `${label}: logo ${layout.width} overflows content ${layout.content}`);
  assert.ok(layout.left >= sidebarPadX + sidebarTopPadX - 1e-9, `${label}: logo left ${layout.left} clips past padding`);
  assert.ok(layout.right <= sidebarWidth - (sidebarPadX + sidebarTopPadX) + 1e-9, `${label}: logo right ${layout.right} clips`);
  assert.ok(
    Math.abs(layout.center - layout.contentCenter) < 1e-9,
    `${label}: logo center ${layout.center} is not centered in content area (${layout.contentCenter})`
  );
  // Symmetric paddings: centered in the content area is centered in the sidebar itself.
  assert.ok(Math.abs(layout.center - sidebarWidth / 2) < 1e-9, `${label}: logo center ${layout.center} is not sidebar center ${sidebarWidth / 2}`);
  assert.equal(layout.width, Math.min(layout.content, logoCap), `${label}: logo width must shrink with the content area and cap at ${logoCap}px`);
  return layout;
}

test("sidebar logo markup shares one centered rule for the static and the growth logo", () => {
  assert.match(html, /<aside class="sidebar" id="app-sidebar">[\s\S]*?<div class="sidebar-top">[\s\S]*?<div class="brand brand-sidebar">[\s\S]*?<button[^>]*id="brand-logo-btn"[^>]*class="brand-logo-btn"[\s\S]*?<img id="brand-mark" class="brand-mark"[\s\S]*?<svg id="growth-logo" class="brand-mark growth-logo"/);
  assert.match(sidebarLogoRule, /width:\s*100%;/);
  assert.match(sidebarLogoRule, /height:\s*auto;/);
  assert.match(sidebarLogoRule, /margin-inline:\s*auto;/);
  // Both logos are block replaced elements: width:100% clamps to max-width, auto margins split the rest.
  assert.match(rule(".brand-mark"), /display:\s*block;/);
  assert.match(logoBtnRule, /width:\s*100%;/);
  assert.match(logoBtnRule, /padding:\s*0;/);
  assert.match(logoBtnRule, /border:\s*0;/);
  // No per-logo override pulls either mark out of the shared rule.
  assert.doesNotMatch(css, /(?:^|\n)#growth-logo\s*\{/);
  assert.doesNotMatch(css, /(?:^|\n)#brand-mark\s*\{/);
  const growthRules = css.match(/(?:^|\n)(?:\.growth-logo[^{]*|#growth-logo[^{]*)\{[^}]*\}/g) || [];
  growthRules.forEach((block) => assert.doesNotMatch(block, /margin|max-width|(?:^|[^-])width:/));
  // The hidden toggle removes the inactive logo with display:none; the shown one keeps the centered box.
  assert.match(css, /\[hidden\]\s*\{\s*display:\s*none\s*!important;\s*\}/);
  assert.match(app, /function showLogo\(el, on\)\s*\{[\s\S]*?setAttribute\("hidden", ""\)/);
});

test("sidebar logo stays centered at every reachable sidebar width", () => {
  assert.equal(sidebarDefault, 336);
  assert.equal(NAV_WIDTH_MIN, 220);
  assert.match(rule(".sidebar"), /padding:\s*1rem\s+0\.9rem;/);
  assert.match(sidebarTopRule, /padding:\s*0\.25rem\s+0\.2rem;/);
  assert.equal(sidebarPadX + sidebarTopPadX, capRem * ROOT_FONT_PX / 2, "2.2rem inset must match sidebar + sidebar-top padding");

  // The before-fix state (clamped logo without auto margins) would put the logo at the left edge here.
  const narrow = assertCentered(220, "min width 220px");
  assert.equal(narrow.width, 220 - 2.2 * ROOT_FONT_PX, "narrow logo fills the content area (shrinks with the sidebar)");
  const atDefault = assertCentered(336, "default width 336px");
  assert.equal(atDefault.width, logoCap, "default logo fills the content area");
  const wide = assertCentered(420, "intermediate width 420px");
  assert.equal(wide.width, logoCap, "wide logo caps at the default content width");
  assert.ok(wide.left > sidebarPadX + sidebarTopPadX, "capped logo is inset from the left padding, not flush left");

  const viewports = [900, 1024, 1280, 1366, 1440, 1920, 2560, 3440];
  for (const viewport of viewports) {
    const max = navMaxPx(viewport);
    assert.ok(max >= NAV_WIDTH_MIN, `viewport ${viewport}: max ${max} must allow the 220px minimum`);
    const widths = new Set([220, 221, 240, 280, 300, 335, 336, 337, 360, 400, 480, 520, 600, max - 1, max]);
    for (const width of widths) {
      if (width < NAV_WIDTH_MIN || width > max) continue;
      assert.equal(clampNavWidth(width, viewport), width, `viewport ${viewport}: ${width}px is reachable`);
      assertCentered(width, `viewport ${viewport} width ${width}`);
    }
  }
});

test("sidebar logo stays centered after a reload with a persisted nav_width", () => {
  // Persisted width goes through the same clamp and sets --sidebar on the shell; the CSS
  // width cap is tied to --sidebar-default, so the centered rule is independent of --sidebar.
  assert.match(css, /--sidebar:\s*var\(--sidebar-default\);/);
  assert.match(rule(".sidebar"), /width:\s*100%;/);
  assert.match(rule(".sidebar"), /max-width:\s*var\(--sidebar\);/);
  assert.match(sidebarLogoRule, /max-width:\s*calc\(var\(--sidebar-default\)/);
  assert.doesNotMatch(sidebarLogoRule, /max-width:\s*calc\(var\(--sidebar\)/);
  assert.match(app, /function applyNavWidth\(px\)\s*\{[\s\S]*?shellEl\.style\.setProperty\("--sidebar", w \+ "px"\);/);
  assert.match(app, /function loadArtifactPrefs\(\)\s*\{[\s\S]*?getItem\(STORAGE_NAV_WIDTH\)[\s\S]*?applyNavWidth\(savedNav\)/);
  assert.match(app, /applySidebarFromGuiPrefs\(p\)\s*\{[\s\S]*?saveNavWidth\(applyNavWidth\(p\.nav_width\)\)/);

  const viewports = [1280, 1920, 3440];
  const saved = [220, 250, 336, 420, 512, 900, 9999];
  for (const viewport of viewports) {
    for (const px of saved) {
      const applied = clampNavWidth(px, viewport);
      assert.ok(applied >= NAV_WIDTH_MIN && applied <= navMaxPx(viewport), `saved ${px} at ${viewport} clamps into range`);
      assertCentered(applied, `reload saved ${px} -> ${applied}px at viewport ${viewport}`);
    }
  }
});

test("mobile overlay sidebar keeps the logo centered at 80vw", () => {
  assert.match(css, /@media \(max-width: 840px\)\s*\{[\s\S]*?\.sidebar\s*\{[^}]*width:\s*80vw;[^}]*padding-top:\s*var\(--mobile-bar, 3\.4rem\);/s);
  // .sidebar keeps the base 1rem 0.9rem horizontal padding on mobile; .sidebar-top keeps 0.25rem 0.2rem.
  for (const viewport of [360, 430, 700, 840]) {
    const width = viewport * 0.8;
    const layout = assertCentered(width, `mobile viewport ${viewport} width ${width.toFixed(1)}`);
    assert.ok(layout.width <= logoCap + 1e-9, "mobile logo never grows past the cap");
  }
});

test("counter-case: header brand, gate logo and brand row keep their layout", () => {
  // Header / gate logo uses the base .brand-mark size and is not affected by the sidebar centering rule.
  const baseMark = rule(".brand-mark");
  assert.match(baseMark, /width:\s*2rem;/);
  assert.match(baseMark, /height:\s*2rem;/);
  assert.doesNotMatch(baseMark, /margin/);
  const gateMark = rule(".gate-card .brand-mark");
  assert.match(gateMark, /width:\s*2\.25rem;/);
  assert.match(gateMark, /height:\s*2\.25rem;/);
  assert.doesNotMatch(gateMark, /margin/);
  assert.match(rule(".brand"), /display:\s*flex;[\s\S]*?align-items:\s*center;[\s\S]*?gap:\s*0\.55rem;/);
  assert.match(html, /<div class="gate-card gate-wide">[\s\S]*?<p class="brand"><img class="brand-mark"[^>]*>Keimling<\/p>/);

  // The "Keimling" name + Overview row stays a full-width space-between flex row.
  assert.match(brandSidebarRule, /flex-direction:\s*column;/);
  assert.match(brandSidebarRule, /align-items:\s*stretch;/);
  assert.match(brandSidebarRule, /width:\s*100%;/);
  const brandRow = rule(".sidebar-brand-row");
  assert.match(brandRow, /display:\s*flex;/);
  assert.match(brandRow, /align-items:\s*center;/);
  assert.match(brandRow, /justify-content:\s*space-between;/);
  assert.doesNotMatch(brandRow, /justify-content:\s*center/);
  assert.match(html, /<div class="sidebar-brand-row">\s*<span class="brand-name">Keimling<\/span>\s*<button[^>]*id="overview-toggle"/);

  // The sidebar itself keeps its padding and clipping rules.
  assert.match(sidebarRule, /display:\s*flex;/);
  assert.match(sidebarRule, /flex-direction:\s*column;/);
  assert.match(sidebarRule, /overflow-x:\s*clip;/);
});
