"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const path = require("node:path");
const logic = require("./static/assets/storage_logic.js");

function root(label, allocatedBytes, extra = {}) {
  return { label, path: `/home/user/${label}`, state: "ok", complete: true, allocatedBytes,
    apparentBytes: allocatedBytes * 2, directories: [], ...extra };
}

function user(username, roots, extra = {}) {
  return { username, role: "consumer", storage: { schemaVersion: 1, roots }, ...extra };
}

test("byte measurements distinguish zero from absent, unsafe and malformed values", () => {
  assert.equal(logic.bytes(0), 0);
  assert.equal(logic.bytes(1024), 1024);
  for (const value of [undefined, null, "1024", -1, 1.5, Infinity, NaN, Number.MAX_SAFE_INTEGER + 1]) {
    assert.equal(logic.bytes(value), null);
  }
});

test("byte formatting uses binary units without hiding unknown values", () => {
  assert.equal(logic.formatBytes(null), "Unknown");
  assert.equal(logic.formatBytes(0), "0 B");
  assert.equal(logic.formatBytes(1024), "1 KiB");
  assert.equal(logic.formatBytes(1024 ** 3), "1 GiB");
});

test("complete totals sum home and shared allocated and apparent independently", () => {
  assert.deepEqual(logic.userTotals(user("u", [root("home", 10), root("shared", 20)])), {
    allocatedBytes: 30, apparentBytes: 60, partial: false, knownRoots: 2,
  });
});

test("partial scans preserve measured lower bounds", () => {
  assert.deepEqual(logic.userTotals(user("u", [root("home", 10, { state: "partial", complete: false }), root("shared", 20)])), {
    allocatedBytes: 30, apparentBytes: 60, partial: true, knownRoots: 2,
  });
});

test("unavailable or missing roots are not counted as empty directories", () => {
  const totals = logic.userTotals(user("u", [root("home", 10), root("shared", 0, { state: "unavailable" })]));
  assert.deepEqual(totals, { allocatedBytes: 10, apparentBytes: 20, partial: true, knownRoots: 1 });
  assert.equal(logic.userTotals(user("u", [root("home", 10)])).partial, true);
  assert.deepEqual(logic.userTotals({ username: "signed-out" }), {
    allocatedBytes: null, apparentBytes: null, partial: true, knownRoots: 0,
  });
});

test("unsupported root labels and report schemas never enter totals", () => {
  assert.equal(logic.userTotals(user("u", [root("nix", 9999)])).allocatedBytes, null);
  assert.equal(logic.userTotals({ storage: { schemaVersion: 2, roots: [root("home", 100)] } }).allocatedBytes, null);
});

test("users include anchors and signed-out accounts and sort largest first, unknown last", () => {
  const source = [user("codex-10", [root("home", 5)]), { username: "no-scan" },
    user("codex-dummy-0", [root("home", 100)], { role: "anchor" }), user("codex-2", [root("home", 5)])];
  assert.deepEqual(logic.selectUsers(source).map((item) => item.username), ["codex-dummy-0", "codex-2", "codex-10", "no-scan"]);
  assert.equal(source[0].username, "codex-10");
});

test("search matches username, current email, root and nested paths", () => {
  const source = [user("codex-1", [root("home", 100, { directories: [{ name: ".codex", path: ".codex", allocatedBytes: 80,
    directories: [{ name: "sessions", path: ".codex/sessions", allocatedBytes: 70 }] }] })], { account: { email: "One@example.com" } })];
  for (const query of ["CODEX-1", "one@example", "/home/user", "sessions"]) {
    assert.equal(logic.selectUsers(source, query).length, 1);
  }
  assert.equal(logic.selectUsers(source, "missing").length, 0);
});

test("directory sorting is allocated-size first and leaves source order untouched", () => {
  const source = { directories: [{ name: "small", path: "small", allocatedBytes: 1 },
    { name: "unknown", path: "unknown" }, { name: "big", path: "big", allocatedBytes: 100 }, null] };
  assert.deepEqual(logic.directories(source).map((item) => item.name), ["big", "small", "unknown"]);
  assert.equal(source.directories[0].name, "small");
});

test("largest directory compares all reported roots without choosing unavailable data", () => {
  const fixture = user("u", [root("home", 200, { directories: [{ name: ".codex", path: ".codex", allocatedBytes: 100 }] }),
    root("shared", 400, { directories: [{ name: "build", path: "build", allocatedBytes: 300 }] }),
    root("shared", 10000, { state: "unavailable", directories: [{ name: "bad", path: "bad", allocatedBytes: 10000 }] })]);
  assert.equal(logic.largestDirectory(fixture).entry.name, "build");
  assert.equal(logic.largestDirectory({}), null);
});

test("bar percentages are bounded and invalid denominators are safe", () => {
  assert.equal(logic.barPercent(25, 100), 25);
  assert.equal(logic.barPercent(200, 100), 100);
  assert.equal(logic.barPercent(0, 0), 0);
  assert.equal(logic.barPercent(null, 100), 0);
  assert.equal(logic.barPercent(100, null), 0);
});

test("storage schema and generated timestamps must be recognized", () => {
  assert.equal(logic.validSnapshot({ schemaVersion: 1, generatedAt: "2026-10-04T12:00:00Z", users: [] }), true);
  assert.equal(logic.validSnapshot({ schemaVersion: 2, generatedAt: "2026-10-04T12:00:00Z", users: [] }), false);
  assert.equal(logic.validSnapshot({ schemaVersion: 1, generatedAt: "bad", users: [] }), false);
  assert.equal(logic.validSnapshot(null), false);
});

test("Capacity stays the default and Storage has an explicit deep link", () => {
  assert.equal(logic.tabFromHash(""), "capacity");
  assert.equal(logic.tabFromHash("#other"), "capacity");
  assert.equal(logic.tabFromHash("#storage"), "storage");
});

test("storage freshness uses both scan and report age plus the server stale flag", () => {
  const now = Date.parse("2026-10-04T12:00:00Z");
  const fixture = { stale: false, storage: { observedAt: "2026-10-04T11:30:00Z" }, lastSeenAt: "2026-10-04T11:59:00Z" };
  assert.equal(logic.isStale(fixture, now), false);
  assert.equal(logic.isStale({ ...fixture, stale: true }, now), true);
  assert.equal(logic.isStale({ ...fixture, storage: { observedAt: "2026-10-04T11:24:59Z" } }, now), true);
  assert.equal(logic.isStale({ ...fixture, lastSeenAt: "2026-10-04T11:24:59Z" }, now), true);
  assert.equal(logic.isStale({ ...fixture, storage: { observedAt: "2026-10-04T11:25:00Z" } }, now), false);
});

test("future malformed and unknown scan dates cannot establish freshness", () => {
  const now = Date.parse("2026-10-04T12:00:00Z");
  for (const observedAt of ["2026-10-04T12:00:01Z", "invalid", "", 123]) {
    assert.equal(logic.isStale({ storage: { observedAt }, lastSeenAt: "2026-10-04T11:59:00Z" }, now), true);
  }
  assert.equal(logic.isStale({}, now), true);
  assert.equal(logic.isStale(null, now), true);
  assert.equal(logic.isStale({ lastSeenAt: "2026-10-04T11:59:00Z" }, now), false);
});

test("Storage UI navigation and readonly fetch are explicit in the shipped assets", () => {
  const html = fs.readFileSync(path.join(__dirname, "static/index.html"), "utf8");
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  assert.match(html, /role="tablist"/);
  assert.match(html, /id="capacity-tab"[^>]+aria-selected="true"/);
  assert.match(html, /id="storage-panel"[^>]+hidden/);
  assert.match(html, /storage_logic\.js/);
  assert.match(app, /fetch\("\/api\/v1\/storage"/);
  assert.match(app, /activeDashboardTab !== "storage" \|\| document\.hidden/);
  assert.match(app, /window\.setInterval\(fetchStorage, 60000\)/);
  assert.match(app, /!user\.storage \? "Awaiting scan" : totals\.knownRoots === 0 \? "Scan unavailable"/);
  assert.match(app, /if \(storageStatus\) renderStorage\(\);\s+storageRequestPending = true/);
  assert.doesNotMatch(app, /innerHTML|\/api\/v1\/storage\/(?:scan|delete|browse)/);
});
