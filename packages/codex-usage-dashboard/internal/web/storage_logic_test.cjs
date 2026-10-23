"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const logic = require("./static/assets/storage_logic.js");

function root(label, allocatedBytes, extra = {}) {
  return { label, path: `/home/user/${label}`, state: "ok", complete: true, allocatedBytes,
    apparentBytes: allocatedBytes * 2, directories: [], ...extra };
}

function user(username, roots, extra = {}) {
  return { username, role: "consumer", storage: { schemaVersion: 1, roots }, ...extra };
}

function quota(label, usedBytes, extra = {}) {
  return { label, path: `/${label}/user`, state: "ok", dataset: `pool/${label}`, scope: label === "home" ? "dataset" : "user",
    usedBytes, quotaBytes: 100, availableBytes: 100 - usedBytes, filesystemAvailableBytes: 1000, quotaKind: "quota", ...extra };
}

function quotaReport(roots, extra = {}) {
  return { schemaVersion: 1, username: "user", observedAt: "2026-10-04T11:59:00Z", roots, ...extra };
}

test("hourly common scans stay fresh for two hours without changing the account threshold", () => {
  const now = Date.parse("2026-10-04T12:00:00Z");
  const common = { stale: false, storage: { observedAt: "2026-10-04T11:00:00Z" } };
  assert.equal(logic.isStale(common, now), true);
  assert.equal(logic.isStale(common, now, 120 * 60 * 1000), false);
  assert.equal(logic.isStale(common, now + 61 * 60 * 1000, 120 * 60 * 1000), true);
  assert.equal(logic.isStale(common, now, NaN), true);
});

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

test("legacy unscanned partial roots with zero entries are unknown, not zero", () => {
  const unscanned = root("shared", 0, { state: "partial", complete: false, entries: 0 });
  assert.equal(logic.rootMeasurement(unscanned, "allocatedBytes"), null);
  assert.equal(logic.rootMeasurement(unscanned, "apparentBytes"), null);
  assert.equal(logic.userTotals(user("u", [unscanned])).knownRoots, 0);
  assert.equal(logic.rootMeasurement(root("home", 0, { entries: 1 }), "allocatedBytes"), 0);
});

test("Duc exposes completed readable-tree indexes with omissions but never stopped prefixes or fake largest directories", () => {
  const partial = root("home", 9999, { scanner: "duc", state: "partial", complete: false, entries: 100,
    directories: [{ name: "prefix", path: "prefix", allocatedBytes: 9999 }] });
  assert.equal(logic.rootMeasurement(partial, "allocatedBytes"), null);
  assert.equal(logic.largestDirectory(user("u", [partial])), null);
  const legacyPartial = { ...partial, scanner: undefined };
  assert.equal(logic.rootMeasurement(legacyPartial, "allocatedBytes"), 9999);
  assert.equal(logic.largestDirectory(user("u", [legacyPartial])), null);
  const complete = root("shared", 20, { scanner: "duc", directories: [{ name: "complete", path: "complete", allocatedBytes: 10 }] });
  assert.equal(logic.largestDirectory(user("u", [partial, complete])).entry.name, "complete");
  const completedWithOmissions = { ...partial, indexedAt: "2026-10-05T08:00:00Z", scanLimit: "", skippedEntries: 1 };
  assert.equal(logic.rootMeasurement(completedWithOmissions, "allocatedBytes"), 9999);
  assert.equal(logic.largestDirectory(user("u", [completedWithOmissions])), null);
  assert.equal(logic.rootMeasurement({ ...completedWithOmissions, scanLimit: "time_limit" }, "allocatedBytes"), null);
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  assert.match(app, /children\.length && \(!partial \|\| root\.scanner === "duc"\)/);
  assert.match(app, /Completed index · skipped entries/);
});

test("Duc cached freshness uses each completed index timestamp and fourteen hours, never fresh publication time", () => {
  const now = Date.parse("2026-10-05T12:00:00Z");
  const indexed = (label, indexedAt) => root(label, 10, { scanner: "duc", indexedAt });
  const fixture = user("u", [indexed("home", "2026-10-05T01:00:00Z"), indexed("shared", "2026-10-05T08:00:00Z")],
    { stale: false, lastSeenAt: "2026-10-05T12:00:00Z" });
  fixture.storage.observedAt = "2026-10-05T12:00:00Z";
  assert.equal(logic.hasDucIndex(fixture), true);
  assert.equal(logic.scanMaxAge(fixture), 14 * 60 * 60 * 1000);
  assert.equal(logic.scanMaxAge(fixture, true), 14 * 60 * 60 * 1000);
  assert.equal(logic.isStale(fixture, now), false);
  assert.equal(logic.isStale(fixture, now + 3 * 60 * 60 * 1000), false);
  assert.equal(logic.isStale(fixture, now + 3 * 60 * 60 * 1000 + 1), true);
  assert.equal(logic.indexObservedAt(fixture), "2026-10-05T01:00:00Z");
  for (const indexedAt of [undefined, "invalid", "2026-10-05T12:00:01Z", "2026-10-04T21:00:00Z"]) {
    assert.equal(logic.isStale(user("u", [indexed("home", indexedAt)]), now), true);
  }
  assert.equal(logic.isStale(user("u", [indexed("home", "2026-10-05T08:00:00Z"),
    root("shared", 0, { scanner: "duc", state: "unavailable", complete: false })]), now), true);
  assert.equal(logic.isStale(user("u", [root("home", 10, { scanner: "duc", state: "partial", complete: false,
    indexedAt: "2026-10-05T08:00:00Z", scanLimit: "", skippedEntries: 1 })]), now), false);
  assert.equal(logic.indexObservedAt({}), null);
  assert.equal(logic.hasDucIndex({}), false);
  assert.equal(logic.scanMaxAge({}), 35 * 60 * 1000);
  assert.equal(logic.scanMaxAge({}, true), 120 * 60 * 1000);
});

test("indexing progress validates fixed phases, timestamps and optional counters without inventing zero", () => {
  const progress = { state: "indexing", startedAt: "2026-10-05T11:55:00Z", updatedAt: "2026-10-05T12:00:00Z" };
  assert.equal(logic.validIndexProgress(progress), true);
  assert.equal(logic.validIndexProgress({ ...progress, files: 0, directories: 1, allocatedBytes: 0 }), true);
  for (const invalid of [null, {}, { ...progress, state: "done" }, { ...progress, updatedAt: "invalid" },
    { ...progress, startedAt: "2026-10-05T12:00:01Z" }, { ...progress, files: -1 },
    { ...progress, directories: "10" }, { ...progress, allocatedBytes: Number.MAX_SAFE_INTEGER + 1 }]) {
    assert.equal(logic.validIndexProgress(invalid), false);
  }
  const now = Date.parse(progress.updatedAt);
  const normalized = logic.indexProgress({ indexProgress: progress }, now);
  assert.equal(normalized.active, true);
  assert.equal(normalized.elapsedSeconds, 300);
  assert.equal(normalized.files, null);
  assert.equal(normalized.directories, null);
  assert.equal(normalized.allocatedBytes, null);
  assert.equal(logic.indexProgress({ indexProgress: { ...progress, files: 0, allocatedBytes: 0 } }, now).files, 0);
  assert.equal(logic.indexProgress({ indexProgress: { ...progress, files: 0, allocatedBytes: 0 } }, now).allocatedBytes, 0);
  assert.equal(logic.indexProgress({}, now), null);
});

test("active indexing expires after thirty seconds even when the old API response still says running", () => {
  const now = Date.parse("2026-10-05T12:00:00Z");
  const progress = { state: "indexing", startedAt: "2026-10-05T11:55:00Z", updatedAt: "2026-10-05T12:00:00Z", files: 123 };
  assert.equal(logic.indexProgress({ indexProgress: progress }, now + 30000).active, true);
  const expired = logic.indexProgress({ indexProgress: progress }, now + 30001);
  assert.equal(expired.state, "interrupted");
  assert.equal(expired.active, false);
  assert.equal(expired.elapsedSeconds, 300, "expired elapsed time stops at last heartbeat, not an ever-growing clock");
  assert.equal(expired.files, 123);
  assert.match(expired.label, /heartbeat expired/);
  assert.equal(logic.indexProgress({ indexProgress: { ...progress, state: "exporting" } }, now).active, true);
  assert.equal(logic.indexProgress({ indexProgress: { ...progress, updatedAt: "2026-10-05T12:10:00Z" } }, now).active, false);
  for (const state of ["waiting", "failed", "interrupted"]) {
    assert.equal(logic.indexProgress({ indexProgress: { ...progress, state } }, now).active, false);
  }
});

test("elapsed progress uses honest time units, never an estimate or completion percentage", () => {
  assert.equal(logic.formatElapsed(0), "0s");
  assert.equal(logic.formatElapsed(59), "59s");
  assert.equal(logic.formatElapsed(60), "1m 0s");
  assert.equal(logic.formatElapsed(3661), "1h 1m");
  assert.equal(logic.formatElapsed(null), "Unknown");
  assert.equal(logic.formatElapsed(-1), "Unknown");
});

test("fast polling is bounded to active/recently-interrupted attempts; waiting and failed never keep it fast", () => {
  const now = Date.parse("2026-10-05T12:00:00Z");
  const progress = { state: "indexing", updatedAt: "2026-10-05T12:00:00Z" };
  const snapshot = { users: [user("u", [root("home", 0, { indexProgress: progress })])] };
  assert.equal(logic.storagePollInterval(snapshot, now), 5000);
  assert.equal(logic.storagePollInterval(snapshot, now + 120000), 5000);
  assert.equal(logic.storagePollInterval(snapshot, now + 120001), 60000);
  for (const state of ["waiting", "failed"]) {
    snapshot.users[0].storage.roots[0].indexProgress = { ...progress, state };
    assert.equal(logic.storagePollInterval(snapshot, now), 60000);
  }
  const common = { users: [], common: { storage: { schemaVersion: 1, scope: "common", roots: [
    root("common", 0, { path: "/common", indexProgress: { ...progress, state: "exporting" } })] } } };
  assert.equal(logic.storagePollInterval(common, now), 5000);
  assert.equal(logic.snapshotProgressRoots(common).length, 1);
  assert.equal(logic.storagePollInterval({ users: [] }, now), 60000);
});

test("unsupported root labels and report schemas never enter totals", () => {
  assert.equal(logic.userTotals(user("u", [root("nix", 9999)])).allocatedBytes, null);
  assert.equal(logic.userTotals({ storage: { schemaVersion: 2, roots: [root("home", 100)] } }).allocatedBytes, null);
});

test("users include anchors and signed-out accounts and sort home ZFS usage first, unknown last", () => {
  const source = [user("codex-10", [root("home", 500)], { filesystemQuota: quotaReport([quota("home", 5)]) }), { username: "no-scan" },
    user("codex-dummy-0", [root("home", 1)], { role: "anchor", filesystemQuota: quotaReport([quota("home", 100)]) }),
    user("codex-2", [root("home", 10)], { filesystemQuota: quotaReport([quota("home", 5)]) })];
  assert.deepEqual(logic.selectUsers(source, "", "home").map((item) => item.username), ["codex-dummy-0", "codex-2", "codex-10", "no-scan"]);
  assert.equal(source[0].username, "codex-10");
});

test("sorting never substitutes partial scans or adds shared user space to home usage", () => {
  const source = [user("no-quota", [root("home", 1000000)]),
    user("largest-shared", [root("home", 1000)], { filesystemQuota: quotaReport([quota("home", 10), quota("shared", 1000000)]) }),
    user("largest-home", [], { filesystemQuota: quotaReport([quota("home", 20)]) })];
  assert.deepEqual(logic.selectUsers(source, "", "home").map((item) => item.username), ["largest-home", "largest-shared", "no-quota"]);
});

test("shared directory sorting keeps directory measurements separate from UID ownership and home usage", () => {
  const source = [user("owned", [root("shared", 10)], { filesystemQuota: quotaReport([quota("shared", 1000)]) }),
    user("directory", [root("shared", 100)], { filesystemQuota: quotaReport([quota("shared", 1)]) }),
    user("empty", [root("shared", 0)]),
    user("unknown", [root("shared", 999, { state: "unavailable" })], { filesystemQuota: quotaReport([quota("home", 9999)]) })];
  assert.deepEqual(logic.selectUsers(source).map((item) => item.username), ["directory", "owned", "empty", "unknown"]);
  assert.deepEqual(logic.selectUsers(source, "", "shared-owned").map((item) => item.username), ["owned", "directory", "empty", "unknown"]);
  assert.deepEqual(logic.selectUsers(source, "directory", "shared-directory").map((item) => item.username), ["directory"]);
  assert.deepEqual(logic.selectUsers(source, "", "invalid").map((item) => item.username), ["directory", "owned", "empty", "unknown"]);
  assert.equal(source[0].username, "owned", "sorting does not mutate incoming snapshots");
});

test("shared ranking includes completed lower bounds but never unfinished index prefixes", () => {
  const source = [user("unfinished", [root("shared", 9999, { scanner: "duc", state: "partial", complete: false })]),
    user("user-10", [root("shared", 10)]), user("user-2", [root("shared", 10)]),
    user("lower-bound", [root("shared", 20, { scanner: "duc", state: "partial", complete: false,
      indexedAt: "2026-10-23T12:00:00Z", skippedEntries: 1 })])];
  assert.deepEqual(logic.selectUsers(source).map((item) => item.username), ["lower-bound", "user-2", "user-10", "unfinished"]);
});

test("filesystem roots require the supported report version and correct accounting scope", () => {
  const fixture = { filesystemQuota: quotaReport([quota("home", 10), quota("shared", 20)]) };
  assert.equal(logic.quotaMeasurement(logic.quotaRoot(fixture, "home"), "usedBytes"), 10);
  assert.equal(logic.quotaMeasurement(logic.quotaRoot(fixture, "shared"), "usedBytes"), 20);
  assert.deepEqual(logic.quotaRoots({ filesystemQuota: quotaReport([], { schemaVersion: 2 }) }), []);
  assert.equal(logic.quotaRoot({ filesystemQuota: quotaReport([quota("home", 99, { scope: "user" })]) }, "home"), null);
  assert.equal(logic.quotaRoot({ filesystemQuota: quotaReport([quota("shared", 99, { scope: "dataset" })]) }, "shared"), null);
  assert.equal(logic.quotaRoot({}, "home"), null);
});

test("shared dataset snapshots are distinct from UID accounting and preserve unknown versus zero", () => {
  const root = { ...quota("shared", 100), path: "/shared", scope: "dataset", datasetBytes: 80, snapshotBytes: 20 };
  const shared = { filesystemQuota: { schemaVersion: 1, scope: "shared", observedAt: "2026-10-23T20:00:00Z", roots: [root] } };
  assert.equal(logic.quotaMeasurement(logic.sharedQuotaRoot(shared), "snapshotBytes"), 20);
  assert.equal(logic.quotaRoot(shared, "shared"), null);
  assert.equal(logic.commonQuotaRoot(shared), null);
  assert.equal(logic.sharedQuotaRoot({ filesystemQuota: quotaReport([quota("shared", 100)]) }), null);
  assert.equal(logic.sharedQuotaRoot(undefined), null);
  for (const change of [{ path: "/shared/user" }, { scope: "user" }]) {
    assert.equal(logic.sharedQuotaRoot({ filesystemQuota: { ...shared.filesystemQuota, roots: [{ ...root, ...change }] } }), null);
  }
  assert.equal(logic.quotaMeasurement({ ...root, snapshotBytes: 0 }, "snapshotBytes"), 0);
  assert.equal(logic.quotaMeasurement({ ...root, snapshotBytes: undefined }, "snapshotBytes"), null);
  assert.equal(logic.quotaMeasurement({ ...root, state: "unavailable" }, "snapshotBytes"), null);
  assert.equal(logic.quotaIsStale(shared, Date.parse("2026-10-23T20:06:00Z")), true);
});

test("shared overview uses only each user's shared directory and ranks known sizes before unknown", () => {
  const source = [user("small", [root("home", 9999), root("shared", 10, { path: "/shared/small" })]),
    user("large", [root("shared", 100, { path: "/shared/large" })]),
    user("empty", [root("shared", 0, { path: "/shared/empty" })]),
    user("mismatch", [root("shared", 99999, { path: "/shared/large" })]), { username: "missing" }];
  const before = JSON.stringify(source);
  const entries = logic.sharedDirectoryEntries(source);
  assert.deepEqual(entries.map(({ user }) => user.username), ["large", "small", "empty", "mismatch", "missing"]);
  assert.equal(entries[0].root, source[1].storage.roots[0]);
  assert.equal(logic.rootMeasurement(entries[2].root, "allocatedBytes"), 0);
  for (const entry of entries.slice(3)) {
    assert.equal(entry.root.path, `/shared/${entry.user.username}`);
    assert.equal(entry.root.state, "unavailable");
    assert.equal(logic.rootMeasurement(entry.root, "allocatedBytes"), null);
    assert.equal(entry.root.directories, undefined);
  }
  assert.equal(JSON.stringify(source), before);
  assert.deepEqual(logic.sharedDirectoryEntries(undefined), []);
  assert.deepEqual(logic.sharedDirectoryEntries(source, "/shared/missing").map(({ user }) => user.username), ["missing"]);
  assert.deepEqual(logic.selectUsers(source, "/shared/missing").map((user) => user.username), ["missing"]);
});

test("shared overview searches nested folders and never presents stopped index prefixes as measured", () => {
  const source = [user("finished", [root("shared", 20, { path: "/shared/finished", directories: [
    { name: "project", path: "project", allocatedBytes: 10, directories: [{ name: "checkpoints", path: "project/checkpoints", allocatedBytes: 5 }] }] })]),
    user("stopped", [root("shared", 999, { path: "/shared/stopped", state: "partial", complete: false, scanner: "duc", scanLimit: "time_limit" })])];
  assert.deepEqual(logic.sharedDirectoryEntries(source, "CHECKPOINTS").map(({ user }) => user.username), ["finished"]);
  assert.deepEqual(logic.sharedDirectoryEntries(source, "no-match"), []);
  const entries = logic.sharedDirectoryEntries(source);
  assert.deepEqual(entries.map(({ user }) => user.username), ["finished", "stopped"]);
  assert.equal(logic.rootMeasurement(entries[1].root, "allocatedBytes"), null);
});

test("shared overview disclosures remember toggles without opening matching user-detail folders", () => {
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  const functions = app.slice(app.indexOf("function storageKey("), app.indexOf("function storageAmount("));
  const container = () => ({ items: [], contains(item) { return this.items.includes(item); }, querySelectorAll() { return this.items; } });
  const storageUsersRoot = container(), storageCommonRoot = container(), storageSharedRoot = container();
  const context = vm.createContext({ storageUsersRoot, storageCommonRoot, storageSharedRoot, storageDisclosureState: new Map(),
    node: () => ({ dataset: {}, handlers: {}, addEventListener(event, callback) { this.handlers[event] = callback; } }) });
  vm.runInContext(functions, context);
  vm.runInContext(`
    const overviewKey = storageKey("codex-2", "shared", "rustred/campaigns", "shared-overview");
    const userKey = storageKey("codex-2", "shared", "rustred/campaigns");
    const overview = storageDisclosure(overviewKey, "storage-directory");
    storageSharedRoot.items.push(overview);
    overview.open = true;
    overview.handlers.toggle();
    const rebuilt = storageDisclosure(overviewKey, "storage-directory");
    const userDetails = storageDisclosure(userKey, "storage-directory");
  `, context);
  assert.equal(vm.runInContext("rebuilt.open", context), true);
  assert.equal(vm.runInContext("userDetails.open", context), false);
  assert.equal(vm.runInContext("overviewKey === userKey", context), false);
  assert.equal(vm.runInContext("storageDisclosures().includes(overview)", context), true);
  vm.runInContext(`
    const more = { name: "show-all" }, sharedSummary = { name: "shared-summary" };
    storageSharedRoot.items = [];
    storageSharedRoot.querySelector = (selector) => selector.startsWith("button") ? more : sharedSummary;
  `, context);
  assert.equal(vm.runInContext("storageDisclosureFocusTarget(overviewKey, true) === more", context), true);
  assert.equal(vm.runInContext("storageDisclosureFocusTarget(userKey, false)", context), null);
  vm.runInContext('storageSharedRoot.querySelector = (selector) => selector === "summary" ? sharedSummary : null', context);
  assert.equal(vm.runInContext("storageDisclosureFocusTarget(overviewKey, true) === sharedSummary", context), true);
});

test("unlimited quotas require an explicit null on available accounting, not an unavailable or missing root", () => {
  assert.equal(logic.quotaLimitText(quota("home", 10, { quotaBytes: null, quotaKind: "none" })), "Unlimited");
  for (const value of [null, quota("home", 10, { state: "unavailable", quotaBytes: null }),
    quota("home", 10, { quotaBytes: undefined }), quota("home", 10, { quotaBytes: -1 })]) {
    assert.equal(logic.quotaLimitText(value), "Unknown");
    assert.equal(logic.quotaUnlimited(value), false);
  }
  assert.equal(logic.quotaMeasurement(quota("home", 10, { state: "unavailable" }), "usedBytes"), null);
});

test("quota free uses authoritative available including zero, unlimited free uses shared filesystem capacity", () => {
  const full = quota("home", 100, { availableBytes: 0 });
  assert.equal(logic.quotaFree(full), 0);
  assert.equal(logic.quotaLimitText(full), "100 B");
  assert.equal(logic.quotaFree(quota("home", 10, { availableBytes: 12 })), 12);
  assert.equal(logic.quotaFree(quota("shared", 10, { quotaBytes: null, quotaKind: "none", availableBytes: null })), 1000);
  assert.equal(logic.quotaFree(quota("shared", 10, { quotaBytes: null, filesystemAvailableBytes: null })), null);
  assert.equal(logic.quotaFree(quota("home", 10, { state: "unavailable", availableBytes: 0 })), null);
});

test("filesystem accounting freshness is independent of directory scan timestamps and expires at five minutes", () => {
  const now = Date.parse("2026-10-04T12:00:00Z");
  const fixture = { quotaStale: false, stale: true, storage: { observedAt: "2026-10-04T10:00:00Z" },
    filesystemQuota: quotaReport([quota("home", 10)]) };
  assert.equal(logic.quotaIsStale(fixture, now), false);
  assert.equal(logic.quotaIsStale({ ...fixture, quotaStale: true }, now), true);
  assert.equal(logic.quotaIsStale({ ...fixture, filesystemQuota: quotaReport([], { observedAt: "2026-10-04T11:55:00Z" }) }, now), false);
  assert.equal(logic.quotaIsStale({ ...fixture, filesystemQuota: quotaReport([], { observedAt: "2026-10-04T11:54:59Z" }) }, now), true);
  for (const observedAt of ["2026-10-04T12:00:01Z", "invalid", "", undefined]) {
    assert.equal(logic.quotaIsStale({ ...fixture, filesystemQuota: quotaReport([], { observedAt }) }, now), true);
  }
  assert.equal(logic.quotaIsStale({}, now), true);
});

test("known scan limit reasons are explicit without inventing a reason for other failures", () => {
  assert.equal(logic.scanLimitText({ scanLimit: "entry_limit" }), "Entry limit reached");
  assert.equal(logic.scanLimitText({ scanLimit: "time_limit" }), "Scan time limit reached");
  assert.equal(logic.scanLimitText({ scanLimit: "cancelled" }), "Scan cancelled");
  assert.equal(logic.scanLimitText({}), "");
  assert.equal(logic.scanLimitText({ scanLimit: "other" }), "");
  assert.equal(logic.scanLimitText({ scanLimit: "toString" }), "");
});

test("search matches username, current email, root and nested paths", () => {
  const source = [user("codex-1", [root("home", 100, { directories: [{ name: ".codex", path: ".codex", allocatedBytes: 80,
    directories: [{ name: "sessions", path: ".codex/sessions", allocatedBytes: 70 }] }] })], { account: { email: "One@example.com" } })];
  for (const query of ["CODEX-1", "one@example", "/home/user", "sessions"]) {
    assert.equal(logic.selectUsers(source, query).length, 1);
  }
  assert.equal(logic.selectUsers(source, "missing").length, 0);
  assert.equal(logic.selectUsers([{ username: "quota-only", filesystemQuota: quotaReport([quota("home", 10)]) }], "/home/user").length, 1);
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
  assert.match(app, /window\.setInterval\(pollStorage, 5000\)/);
  assert.match(app, /!user\.storage \? "Awaiting index" : totals\.knownRoots === 0 \? "Index unavailable"/);
  assert.match(app, /storageMetric\("Home ZFS used", storageLogic\.quotaMeasurement\(homeQuota, "usedBytes"\)\)/);
  assert.match(app, /storageLogic\.quotaUnlimited\(root\) \? "Filesystem free" : "Available"/);
  assert.match(app, /Largest indexed directory/);
  assert.match(app, /Complete cached index/);
  assert.doesNotMatch(app, /Largest measured directory/);
  assert.match(app, /storageLogic\.scanLimitText\(root\)/);
  assert.doesNotMatch(app, /storageMetric\("(?:Allocated total|Apparent total)"/);
  assert.match(html, /Completed indexes with skipped entries are lower bounds, not quota totals/);
  assert.match(html, /Interrupted scans keep the previous index/);
  assert.match(html, /Filesystem free is shared capacity, never added across accounts/);
  assert.match(app, /if \(storageStatus && Date\.now\(\) - storageLastRenderAt >= 60000\) renderStorage\(\);/);
  assert.doesNotMatch(app, /innerHTML|\/api\/v1\/storage\/(?:scan|delete|browse)/);
});

test("shipped progress bars are accessible indeterminate activity, respect reduced motion and avoid hidden-tab polling", () => {
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  const styles = fs.readFileSync(path.join(__dirname, "static/assets/styles.css"), "utf8");
  const progress = app.slice(app.indexOf("function renderStorageIndexProgress(root)"), app.indexOf("function renderFilesystemQuota(user, label)"));
  assert.match(progress, /bar\.setAttribute\("role", "progressbar"\)/);
  assert.match(progress, /aria-valuetext.*percentage are unknown/);
  assert.doesNotMatch(progress, /aria-valuenow|aria-valuemax|aria-valuemin/);
  assert.match(progress, /if \(progress\.active\)/);
  assert.match(progress, /if \(value !== null\)/);
  assert.match(progress, /quiet counter does not mean indexing has stopped/);
  assert.match(styles, /@media \(prefers-reduced-motion: reduce\) \{\s*\.storage-index-progress-fill \{ animation: none/);
  const poll = app.slice(app.indexOf("function pollStorage()"), app.indexOf("function setDashboardTab("));
  assert.match(poll, /activeDashboardTab !== "storage" \|\| document\.hidden/);
  assert.match(poll, /expireStorageProgressHeartbeat\(\)/);
  assert.match(poll, /if \(storageRequestPending\) return/);
  assert.match(poll, /storageLogic\.storagePollInterval\(storageStatus\)/);
  assert.match(app, /if \(Date\.now\(\) - cleanupLastFetchAt >= 60000\) fetchCleanup\(\)/);
});

test("an expired heartbeat repaints once, not on every poll, and pending requests cannot keep a false spinner", () => {
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  const functions = app.slice(app.indexOf("function expireStorageProgressHeartbeat()"), app.indexOf("function setDashboardTab("));
  const now = Date.parse("2026-10-05T12:00:40Z");
  const rootWithProgress = root("home", 10, { path: "/home/u", indexProgress: { state: "indexing", updatedAt: "2026-10-05T12:00:00Z" } });
  let renders = 0;
  let fetches = 0;
  const states = new Map([["/home/u", "indexing"]]);
  const context = vm.createContext({ storageLogic: logic, Date: { now: () => now }, document: { hidden: false },
    storageStatus: { users: [user("u", [rootWithProgress])] }, storageProgressRenderedStates: states,
    storageLastFetchAt: now, storageRequestPending: true, activeDashboardTab: "storage",
    renderStorage: () => { renders++; states.set("/home/u", "interrupted"); }, fetchStorage: () => { fetches++; } });
  vm.runInContext(functions, context);
  vm.runInContext("pollStorage(); pollStorage(); pollStorage()", context);
  assert.equal(renders, 1);
  assert.equal(fetches, 0);
  vm.runInContext('activeDashboardTab = "capacity"; storageProgressRenderedStates.clear(); pollStorage()', context);
  assert.equal(renders, 1);
  assert.equal(fetches, 0);
});

test("common accounting and directory reports require host scope, exact path and dataset accounting", () => {
  const common = { storage: { schemaVersion: 1, scope: "common", roots: [root("common", 20, { path: "/common" })] },
    filesystemQuota: { schemaVersion: 1, scope: "common", roots: [quota("common", 10, { path: "/common", scope: "dataset" })] } };
  assert.equal(logic.commonRoot(common).allocatedBytes, 20);
  assert.equal(logic.commonQuotaRoot(common).usedBytes, 10);
  assert.equal(logic.commonRoot({ storage: { ...common.storage, scope: "user" } }), null);
  assert.equal(logic.commonQuotaRoot({ filesystemQuota: { ...common.filesystemQuota, scope: "user" } }), null);
  assert.equal(logic.commonRoot({ storage: { ...common.storage, roots: [root("common", 50, { path: "/common/other" })] } }), null);
  assert.equal(logic.commonQuotaRoot({ filesystemQuota: { ...common.filesystemQuota, roots: [quota("common", 50, { path: "/common", scope: "user" })] } }), null);
  assert.equal(logic.commonRoot(null), null);
  assert.equal(logic.commonQuotaRoot({}), null);
  assert.equal(logic.userTotals({ storage: common.storage }).allocatedBytes, null);
});

test("common ZFS live and snapshot components preserve observed zero and never substitute directory totals", () => {
  const total = quota("common", 100, { path: "/common", scope: "dataset", datasetBytes: 60, snapshotBytes: 0,
    childDatasetBytes: 30, reservationBytes: 10 });
  assert.equal(logic.quotaMeasurement(total, "usedBytes"), 100);
  assert.equal(logic.quotaMeasurement(total, "datasetBytes"), 60);
  assert.equal(logic.quotaMeasurement(total, "snapshotBytes"), 0);
  assert.equal(logic.quotaMeasurement({ ...total, state: "unavailable" }, "datasetBytes"), null);
  assert.equal(logic.quotaMeasurement({ ...total, snapshotBytes: undefined }, "snapshotBytes"), null);
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  const common = app.slice(app.indexOf("function renderStorageCommon()"), app.indexOf("function renderUserCleanup(user)"));
  assert.match(common, /storageMetric\("Total used", storageLogic\.quotaMeasurement\(quota, "usedBytes"\)\)/);
  assert.match(common, /storageMetric\("Live dataset", storageLogic\.quotaMeasurement\(quota, "datasetBytes"\)\)/);
  assert.match(common, /storageMetric\("Snapshots", storageLogic\.quotaMeasurement\(quota, "snapshotBytes"\)\)/);
  assert.match(common, /value !== null && value > 0/);
  assert.doesNotMatch(common, /root\.allocatedBytes.*usedBytes|renderUserCleanup|startUserCleanup/);
});

test("cleanup snapshots reject unrecognized states, duplicate accounts and path-like usernames", () => {
  assert.equal(logic.validCleanupSnapshot({ enabled: true, actions: [{ username: "lcnbr", state: "idle" }] }), true);
  for (const value of [null, {}, { enabled: "yes", actions: [] }, { enabled: true, actions: [{ username: "lcnbr", state: "delete" }] },
    { enabled: true, actions: [{ username: "lcnbr", state: "idle" }, { username: "lcnbr", state: "running" }] },
    { enabled: true, actions: [{ username: "../../common", state: "idle" }] }]) {
    assert.equal(logic.validCleanupSnapshot(value), false);
  }
  for (const username of ["lcnbr", "codex-1", "codex-dummy-0"]) assert.equal(logic.cleanupUsername(username), true);
  for (const username of [null, "", "/common", "../lcnbr", "lcnbr\n", "foo;rm", "foo/bar"]) assert.equal(logic.cleanupUsername(username), false);
});

test("cleanup only offers explicit enabled users, never demo or pending work, and retains per-user cooldown", () => {
  const now = Date.parse("2026-10-04T12:00:00Z");
  const snapshot = { enabled: true, actions: [{ username: "lcnbr", state: "idle" }, { username: "codex-1", state: "running" },
    { username: "codex-2", state: "succeeded", startedAt: "2026-10-04T11:59:30Z" }] };
  assert.equal(logic.cleanupAvailable(snapshot, "lcnbr", false, false, now), true);
  assert.equal(logic.cleanupAvailable(snapshot, "missing", false, false, now), false);
  assert.equal(logic.cleanupAvailable(snapshot, "lcnbr", true, false, now), false);
  assert.equal(logic.cleanupAvailable(snapshot, "lcnbr", false, true, now), false);
  assert.equal(logic.cleanupAvailable({ ...snapshot, enabled: false }, "lcnbr", false, false, now), false);
  assert.equal(logic.cleanupAvailable(snapshot, "codex-1", false, false, now), false);
  assert.equal(logic.cleanupAvailable(snapshot, "codex-2", false, false, now), false);
  assert.equal(logic.cleanupCooldown(snapshot.actions[2], now), 30);
  assert.equal(logic.cleanupAvailable(snapshot, "codex-2", false, false, now + 30000), true);
  assert.match(logic.cleanupStateText({ username: "lcnbr", state: "busy" }), /skipped.*not stopped/);
});

test("cleanup requests fix the endpoint and uv-prune action; no arbitrary path or force controls are accepted", () => {
  const request = logic.cleanupRequest("lcnbr");
  assert.equal(request.url, "/api/v1/cleanup");
  assert.equal(request.options.method, "POST");
  assert.equal(request.options.mode, "same-origin");
  assert.equal(request.options.credentials, "same-origin");
  assert.equal(request.options.headers["Content-Type"], "application/json");
  assert.equal(request.options.headers["X-Cleanup-Intent"], "uv-prune");
  assert.deepEqual(JSON.parse(request.options.body), { username: "lcnbr", action: "uv-prune" });
  for (const username of ["/common", "../../home/user", "user/.cache/uv", "user?force=true"]) {
    assert.equal(logic.cleanupRequest(username), null);
  }
});

function cleanupHarness(fetch, confirm = () => true, extra = {}) {
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  const functions = app.slice(app.indexOf("async function fetchCleanup()"), app.indexOf("function renderStorageUser(user)"));
  const context = vm.createContext({ storageLogic: logic, fetch, AbortController,
    window: { confirm, setTimeout: () => 1, clearTimeout: () => {} }, document: { hidden: false },
    screenReaderStatus: {}, renderStorage: () => {}, fetchStorage: () => {}, ...extra });
  vm.runInContext(`let cleanupStatus = {enabled:true,actions:[{username:"lcnbr",state:"idle"}]};
    let cleanupRequestPending = false; let cleanupLastFetchAt = 0; let cleanupMutationRevision = 0;
    let cleanupStatusUnavailable = false; let cleanupCooldownPending = false;
    const cleanupPendingUsers = new Set(); const cleanupUncertainUsers = new Set(); const cleanupErrors = new Map();
    let activeDashboardTab = "storage"; let storageStatus = {users:[{username:"lcnbr"}],demo:false};\n${functions}`, context);
  return { run: (code) => vm.runInContext(code, context), context };
}

test("cleanup confirmation cancellation, demo mode and unknown users never send mutations", async () => {
  let calls = 0;
  let prompt = "";
  const harness = cleanupHarness(async () => { calls++; }, (text) => { prompt = text; return false; });
  await harness.run('startUserCleanup("lcnbr")');
  assert.match(prompt, /for lcnbr/);
  assert.match(prompt, /local virtual environments, build targets and history are untouched/);
  assert.match(prompt, /no apps are stopped/);
  harness.run("storageStatus.demo = true");
  await harness.run('startUserCleanup("lcnbr")');
  await harness.run('startUserCleanup("other")');
  assert.equal(calls, 0);
});

test("an in-flight cleanup remains disabled across renders and duplicate clicks", async () => {
  let resolvePost;
  const calls = [];
  const running = { username: "lcnbr", state: "running", startedAt: "2026-10-04T12:00:00Z" };
  const harness = cleanupHarness(async (url, options) => {
    calls.push({ url, options });
    if (options.method === "POST") return new Promise((resolve) => { resolvePost = resolve; });
    return { ok: true, json: async () => ({ enabled: true, actions: [running] }) };
  });
  const first = harness.run('startUserCleanup("lcnbr")');
  assert.equal(harness.run('cleanupPendingUsers.has("lcnbr")'), true);
  await harness.run('startUserCleanup("lcnbr")');
  assert.equal(calls.filter((call) => call.options.method === "POST").length, 1);
  resolvePost({ ok: true, json: async () => running });
  await first;
  await new Promise(setImmediate);
  assert.equal(harness.run('cleanupStatus.actions[0].state'), "running");
  assert.equal(harness.run('storageLogic.cleanupAvailable(cleanupStatus,"lcnbr")'), false);
});

test("a status response racing a mutation cannot replace the accepted running state with idle", async () => {
  let resolveGet;
  const running = { username: "lcnbr", state: "running" };
  const harness = cleanupHarness(async (url, options) => options.method === "POST"
    ? { ok: true, json: async () => running } : new Promise((resolve) => { resolveGet = resolve; }));
  const status = harness.run("fetchCleanup()");
  await harness.run('startUserCleanup("lcnbr")');
  resolveGet({ ok: true, json: async () => ({ enabled: true, actions: [{ username: "lcnbr", state: "idle" }] }) });
  await status;
  assert.equal(harness.run('cleanupStatus.actions[0].state'), "running");
});

test("uncertain network results stay disabled until a successful status check", async () => {
  let offline = true;
  const harness = cleanupHarness(async () => {
    if (offline) throw new Error("offline");
    return { ok: true, json: async () => ({ enabled: true, actions: [{ username: "lcnbr", state: "idle" }] }) };
  });
  await harness.run('startUserCleanup("lcnbr")');
  await new Promise(setImmediate);
  assert.equal(harness.run('cleanupUncertainUsers.has("lcnbr")'), true);
  offline = false;
  await harness.run("fetchCleanup()");
  assert.equal(harness.run('cleanupUncertainUsers.has("lcnbr")'), false);
  assert.equal(harness.run('cleanupErrors.has("lcnbr")'), false);
  assert.equal(harness.run("cleanupStatusUnavailable"), false);
});

test("status failures disable cleanup and an expired cooldown triggers a final re-render", async () => {
  let renders = 0;
  const harness = cleanupHarness(async () => { throw new Error("offline"); }, () => true,
    { renderStorage: () => { renders++; } });
  await harness.run("fetchCleanup()");
  assert.equal(harness.run("cleanupStatusUnavailable"), true);
  await harness.run('startUserCleanup("lcnbr")');
  assert.equal(harness.run('cleanupPendingUsers.has("lcnbr")'), false);
  harness.run("cleanupStatusUnavailable = false; cleanupCooldownPending = true; pollCleanup()");
  assert.equal(renders, 2);
  assert.equal(harness.run("cleanupCooldownPending"), false);
});

test("shipped controls separate common read-only storage from confirmed per-user cleanup and poll running jobs", () => {
  const html = fs.readFileSync(path.join(__dirname, "static/index.html"), "utf8");
  const app = fs.readFileSync(path.join(__dirname, "static/assets/app.js"), "utf8");
  const common = app.slice(app.indexOf("function renderStorageCommon()"), app.indexOf("function renderUserCleanup(user)"));
  assert.match(html, /id="storage-common"/);
  assert.match(html, /project files, local virtual environments, build targets and history are untouched/i);
  assert.match(common, /Shared across accounts · read-only/);
  assert.doesNotMatch(common, /renderUserCleanup|startUserCleanup/);
  assert.match(app, /button\.type = "button"/);
  assert.match(app, /status\.setAttribute\("role", "status"\)/);
  assert.match(app, /window\.setInterval\(pollCleanup, 3000\)/);
  assert.doesNotMatch(app, /--force|--ci|\/api\/v1\/cleanup\//);
});
