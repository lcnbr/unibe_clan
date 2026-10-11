"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const html = fs.readFileSync(path.join(__dirname, "static/index.html"), "utf8");

test("dashboard controls and data regions keep unique stable identifiers", () => {
  const ids = Array.from(html.matchAll(/\bid="([^"]+)"/g), (match) => match[1]);
  assert.equal(new Set(ids).size, ids.length);
  for (const id of [
    "capacity-tab", "storage-tab", "capacity-panel", "storage-panel",
    "accounts", "user-mapping", "timeline", "storage-common", "storage-users",
    "localunitarity-filter", "dummy-user-filter", "sort-mode", "priority-basis",
    "selection-count", "user-mapping-count", "updated-at", "connection-label",
    "timeline-earlier", "timeline-now", "adjustment-detail", "tracking-copy",
    "storage-search", "storage-refresh", "storage-count", "storage-request-status",
    "usage-credits-copy", "storage-copy", "storage-footer", "screen-reader-status",
  ]) {
    assert.ok(ids.includes(id), `${id} remains available`);
  }
});

test("secondary views are accessible native disclosures without discarding their content", () => {
  for (const id of ["user-mapping-section", "timeline-section"]) {
    const opening = html.match(new RegExp(`<details\\b[^>]*\\bid="${id}"[^>]*>`));
    assert.ok(opening, `${id} is a native details element`);
    assert.doesNotMatch(opening[0], /\bopen(?:\s|=|>)/);
  }
  assert.match(html, /<summary[^>]*>\s*<h2 id="user-mapping-heading">/);
  assert.match(html, /<summary[^>]*>\s*<h2 id="timeline-heading">/);
  assert.match(html, /How storage is measured and cleaned/);
  assert.match(html, /no percentage or estimated finish time/);
  assert.match(html, /Busy caches are skipped without stopping apps/);
  assert.match(html, /Unreported balances are not assumed to be zero/);
  assert.match(html, /not unique ZFS physical usage/);
});

test("render scheduler loads before the app without external scripts", () => {
  const scripts = Array.from(html.matchAll(/<script\b[^>]*\bsrc="([^"]+)"/g), (match) => match[1]);
  assert.ok(scripts.includes("/assets/render_logic.js"));
  assert.ok(scripts.indexOf("/assets/render_logic.js") < scripts.indexOf("/assets/app.js"));
  assert.ok(scripts.every((src) => src.startsWith("/assets/")));
  assert.match(html, /name="viewport" content="width=device-width, initial-scale=1"/);
});
