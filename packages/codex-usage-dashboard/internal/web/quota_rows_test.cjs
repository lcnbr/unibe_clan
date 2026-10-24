"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const quota = require("./static/assets/quota_rows.js");

// A small DOM model exercises the decorative-copy boundary without adding a
// browser/runtime dependency to the package checks.
class Element {
  constructor(tagName, doc) {
    this.nodeType = 1;
    this.tagName = tagName.toUpperCase();
    this.ownerDocument = doc;
    this.childNodes = [];
    this.attrs = new Map();
    this.dataset = {};
    this.style = { values: {}, setProperty(name, value) { this.values[name] = value; } };
    this.classList = {
      add: (...values) => { this.className = [...new Set([...this.className.split(/\s+/).filter(Boolean), ...values])].join(" "); },
      contains: (value) => this.className.split(/\s+/).includes(value),
    };
  }
  get children() { return this.childNodes.filter((node) => node.nodeType === 1); }
  get className() { return this.getAttribute("class") || ""; }
  set className(value) { this.setAttribute("class", value); }
  setAttribute(name, value) { this.attrs.set(name, String(value)); }
  hasAttribute(name) { return this.attrs.has(name); }
  getAttribute(name) { return this.attrs.get(name) ?? null; }
  append(...nodes) {
    for (const node of nodes) {
      if (node.parentNode) node.parentNode.childNodes.splice(node.parentNode.childNodes.indexOf(node), 1);
      node.parentNode = this;
      this.childNodes.push(node);
    }
  }
  get textContent() { return this.childNodes.map((node) => node.textContent).join(""); }
  set textContent(value) {
    for (const child of this.childNodes) child.parentNode = null;
    this.childNodes = [];
    this.append(this.ownerDocument.createTextNode(String(value)));
  }
}
const doc = {
  createElement(tag) { return new Element(tag, this); },
  createTextNode(data) { return { nodeType: 3, data, ownerDocument: this, get textContent() { return this.data; } }; },
};
function element(tag, text = "", attrs = {}) {
  const node = doc.createElement(tag);
  if (text) node.textContent = text;
  for (const [name, value] of Object.entries(attrs)) node.setAttribute(name, value);
  return node;
}
function descendants(node) { return [node, ...node.children.flatMap(descendants)]; }
function accountRow() {
  const row = element("tr");
  for (const [index, key] of ["account-identity", "remaining-cell", "reset-cell", "reset-credits-cell", "usage-credits-cell", "lifetime-cell", "users-cell", "chats-cell"].entries()) {
    const cell = element(index === 0 ? "th" : "td", "", { class: key });
    cell.dataset.shortLabel = key;
    if (index === 0) {
      cell.append(element("button", "localunitarity+1", {
        id: "original-control", class: "account-select-button", "data-account-select": "account-1", "data-sort-key": "account",
        "data-inspect-account": "account-1", "data-disclosure-key": "disclosure", "aria-expanded": "true", tabindex: "0", onclick: "behavior()",
      }));
    } else cell.append(element("span", index === 2 ? "5d12h" : "0", index === 1
      ? { role: "meter", "aria-valuemin": "0", "aria-valuemax": "100", "aria-valuenow": "47" }
      : { "data-compact-countdown": "123" }));
    row.append(cell);
  }
  return row;
}

test("remaining quota distinguishes unknown, zero, fallback usage, and clamped percentages", () => {
  for (const value of [null, undefined, {}, { usedPercent: null }, { usedPercent: "" }, { usedPercent: false }, { remainingPercent: "", usedPercent: NaN }]) {
    assert.equal(quota.remainingFromUsage(value), null);
  }
  assert.equal(quota.remainingFromUsage({ remainingPercent: 0, usedPercent: 47 }), 0);
  assert.equal(quota.remainingFromUsage({ remainingPercent: "47", usedPercent: 100 }), 47);
  assert.equal(quota.remainingFromUsage({ usedPercent: 99 }), 1);
  assert.equal(quota.remainingFromUsage({ usedPercent: 0 }), 100);
  assert.equal(quota.remainingFromUsage({ remainingPercent: -1 }), 0);
  assert.equal(quota.remainingFromUsage({ remainingPercent: 101 }), 100);
});

test("row thresholds match remaining percentage with exact 20 and 50 boundaries", () => {
  assert.equal(quota.state(null), "unknown");
  for (const value of [0, 1, 19.999]) assert.equal(quota.state(value), "danger");
  for (const value of [20, 47, 49.999]) assert.equal(quota.state(value), "warning");
  for (const value of [50, 100]) assert.equal(quota.state(value), "healthy");
});

test("each cell clips at the single full row boundary, including row padding", () => {
  assert.equal(quota.clippedWidth(10, 1000, 0, 16, 200), 0);
  assert.equal(quota.clippedWidth(10, 1000, 1, 16, 200), 4);
  assert.equal(quota.clippedWidth(10, 1000, 47, 16, 200), 200);
  assert.equal(quota.clippedWidth(10, 1000, 47, 410, 200), 70);
  assert.equal(quota.clippedWidth(10, 1000, 47, 610, 200), 0);
  assert.equal(quota.clippedWidth(10, 1000, 100, 810, 194), 194);
  assert.equal(quota.clippedWidth(10, 296, 47, 16, 0), 0);
});

test("all approved fills choose contrasting ink in every palette", () => {
  const palettes = [["#b3d4a0", "#e0b05a", "#ff7a73"], ["#e7bb74", "#ffb693", "#ff7a73"], ["#315e3f", "#87520c", "#a1382a"]];
  for (const [index, fills] of palettes.entries()) {
    for (const fill of fills) {
      const ink = quota.contrastingInk(fill);
      assert.equal(ink, index === 2 ? "#fffdf5" : "#11150f");
      assert.ok(quota.contrast(fill, ink) > 6.3, `${fill} contrast`);
    }
  }
});

test("visual copies retain geometry without duplicate controls, focus targets, IDs, or behavior attributes", () => {
  const row = accountRow();
  const record = quota.decorateRow(row, 47);
  assert.equal(row.children.length, 8, "the table still has exactly its eight data cells");
  assert.equal(descendants(row).filter((node) => node.tagName === "BUTTON").length, 1);
  assert.equal(descendants(row).filter((node) => node.hasAttribute("data-account-select")).length, 1);
  assert.equal(descendants(row).filter((node) => node.getAttribute("role") === "meter").length, 1);
  assert.equal(record.cells.length, 8);
  for (const { ink } of record.cells) {
    assert.equal(ink.getAttribute("aria-hidden"), "true");
    assert.ok(ink.hasAttribute("inert"));
    for (const node of descendants(ink)) {
      assert.doesNotMatch(node.tagName, /^(BUTTON|A|INPUT|SELECT|TEXTAREA|DETAILS|SUMMARY)$/);
      for (const name of node.attrs.keys()) assert.ok(["class", "style", ...(node === ink ? ["aria-hidden", "inert"] : [])].includes(name), name);
    }
  }
  const control = record.cells[0].content.children[0];
  assert.equal(control.getAttribute("id"), "original-control");
  assert.equal(control.getAttribute("data-account-select"), "account-1");
  assert.ok(record.cells[0].ink.children[0].classList.contains("quota-copy-expanded"));
});

test("clock copies follow textContent replacement through stable leaf elements", () => {
  const record = quota.decorateRow(accountRow(), 47);
  const clock = record.cells[2].content.children[1];
  const inkClock = record.cells[2].ink.children[1];
  const oldText = clock.childNodes[0];
  clock.textContent = "Due";
  assert.equal(oldText.parentNode, null, "the app replaces the old text node");
  quota.syncText([record]);
  assert.equal(inkClock.textContent, "Due");
  const currentInkText = inkClock.childNodes[0];
  quota.syncText([record]);
  assert.equal(inkClock.childNodes[0], currentInkText, "unchanged countdowns do not produce mutations");
  clock.textContent = "4h01m";
  quota.syncText([record]);
  assert.equal(inkClock.textContent, "4h01m");
  assert.equal(inkClock.hasAttribute("data-compact-countdown"), false);
});

test("unknown rows have their own state and no numeric fill or ink copies", () => {
  const row = accountRow();
  const record = quota.decorateRow(row, null);
  assert.equal(row.dataset.quotaState, "unknown");
  assert.equal(row.style.values["--quota-left"], undefined);
  assert.equal(record.cells.length, 0);
  assert.equal(descendants(row).some((node) => node.classList.contains("quota-cell-ink")), false);
  assert.equal(descendants(row).filter((node) => node.tagName === "BUTTON").length, 1);
  const zero = quota.decorateRow(accountRow(), 0);
  assert.equal(zero.row.dataset.quotaState, "danger");
  assert.equal(zero.row.style.values["--quota-left"], "0%");
});

test("quota assets load before the app and provide accessible media fallbacks", () => {
  const html = fs.readFileSync(path.join(__dirname, "static/index.html"), "utf8");
  const css = fs.readFileSync(path.join(__dirname, "static/assets/quota_rows.css"), "utf8");
  assert.ok(html.indexOf('/assets/quota_rows.js') < html.indexOf('/assets/app.js'));
  assert.ok(html.indexOf('/assets/quota_rows.css') > html.indexOf('/assets/terminal_layout.css'));
  assert.match(css, /@media \(forced-colors: active\)/);
  assert.match(css, /@media \(prefers-reduced-motion: reduce\)/);
  assert.match(css, /pointer-events: none/);
  assert.match(css, /repeating-linear-gradient/);
});
