"use strict";

(function exposeStorageLogic(root, factory) {
  const logic = factory();
  if (typeof module === "object" && module.exports) {
    module.exports = logic;
  } else {
    root.StorageLogic = logic;
  }
})(typeof globalThis === "object" ? globalThis : this, function storageLogicFactory() {
  function bytes(value) {
    return typeof value === "number" && Number.isSafeInteger(value) && value >= 0 ? value : null;
  }

  function formatBytes(value) {
    const amount = bytes(value);
    if (amount === null) {
      return "Unknown";
    }
    const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
    const index = amount === 0 ? 0 : Math.min(units.length - 1, Math.floor(Math.log(amount) / Math.log(1024)));
    const scaled = amount / (1024 ** index);
    return `${scaled.toLocaleString(undefined, { maximumFractionDigits: index === 0 ? 0 : 1 })} ${units[index]}`;
  }

  function roots(user) {
    const storage = user && user.storage;
    if (!storage || storage.schemaVersion !== 1 || !Array.isArray(storage.roots)) {
      return [];
    }
    return storage.roots.filter((root) => root && (root.label === "home" || root.label === "shared"));
  }

  function rootMeasurement(root, key) {
    if (!root || !["ok", "partial"].includes(root.state) || (root.state === "partial" && root.entries === 0)) {
      return null;
    }
    if (root.scanner === "duc" && root.state === "partial" &&
      (root.scanLimit || typeof root.indexedAt !== "string" || !Number.isFinite(Date.parse(root.indexedAt)))) return null;
    return bytes(root[key]);
  }

  function hasDucIndex(user) {
    const report = user && user.storage;
    return Boolean(report && Array.isArray(report.roots) && report.roots.some((root) => root && root.scanner === "duc"));
  }

  function scanMaxAge(user, common = false) {
    return (hasDucIndex(user) ? 14 * 60 : common ? 120 : 35) * 60 * 1000;
  }

  function indexObservedAt(user) {
    const report = user && user.storage;
    const indexed = report && Array.isArray(report.roots)
      ? report.roots.filter((root) => root && root.scanner === "duc" && ["ok", "partial"].includes(root.state))
        .map((root) => root.indexedAt).filter((value) => typeof value === "string" && Number.isFinite(Date.parse(value))) : [];
    return indexed.length ? indexed.sort((a, b) => Date.parse(a) - Date.parse(b))[0] : null;
  }

  function validIndexProgress(progress) {
    if (!progress || !["indexing", "exporting", "waiting", "failed", "interrupted"].includes(progress.state)) return false;
    const updated = typeof progress.updatedAt === "string" ? Date.parse(progress.updatedAt) : NaN;
    const started = progress.startedAt == null ? null : typeof progress.startedAt === "string" ? Date.parse(progress.startedAt) : NaN;
    return Number.isFinite(updated) && (started === null || Number.isFinite(started) && started <= updated) &&
      ["files", "directories", "allocatedBytes"].every((field) => progress[field] == null || bytes(progress[field]) !== null);
  }

  function indexProgress(root, nowMs = Date.now()) {
    const progress = root && root.indexProgress;
    if (!validIndexProgress(progress) || !Number.isFinite(nowMs)) return null;
    const updated = Date.parse(progress.updatedAt);
    const fresh = updated <= nowMs + 5000 && nowMs - updated <= 30000;
    const runningState = progress.state === "indexing" || progress.state === "exporting";
    const state = runningState && !fresh ? "interrupted" : progress.state;
    const active = fresh && (state === "indexing" || state === "exporting");
    const labels = { indexing: "Indexing directory metadata", exporting: "Preparing directory breakdown",
      waiting: fresh ? "Waiting for another index" : "Last attempt waited for another index",
      failed: "Last indexing attempt failed", interrupted: "Indexing heartbeat expired" };
    const started = typeof progress.startedAt === "string" ? Date.parse(progress.startedAt) : NaN;
    return { state, active, fresh, label: labels[state], updatedAt: progress.updatedAt,
      startedAt: Number.isFinite(started) ? progress.startedAt : null,
      elapsedSeconds: Number.isFinite(started) ? Math.max(0, Math.floor(((active ? nowMs : updated) - started) / 1000)) : null,
      files: bytes(progress.files), directories: bytes(progress.directories), allocatedBytes: bytes(progress.allocatedBytes) };
  }

  function formatElapsed(seconds) {
    const value = bytes(seconds);
    if (value === null) return "Unknown";
    const hours = Math.floor(value / 3600);
    const minutes = Math.floor((value % 3600) / 60);
    const remainder = value % 60;
    return hours > 0 ? `${hours}h ${minutes}m` : minutes > 0 ? `${minutes}m ${remainder}s` : `${remainder}s`;
  }

  function snapshotProgressRoots(snapshot) {
    const users = snapshot && Array.isArray(snapshot.users) ? snapshot.users : [];
    return users.flatMap((user) => roots(user)).concat(commonRoot(snapshot && snapshot.common) || []).filter((root) => validIndexProgress(root.indexProgress));
  }

  function storagePollInterval(snapshot, nowMs = Date.now()) {
    const recent = snapshotProgressRoots(snapshot).some((root) => {
      const progress = root.indexProgress;
      const updated = Date.parse(progress.updatedAt);
      return ["indexing", "exporting", "interrupted"].includes(progress.state) && Number.isFinite(nowMs) &&
        updated <= nowMs + 5000 && nowMs - updated <= 120000;
    });
    return recent ? 5000 : 60000;
  }

  function quotaRoots(user) {
    const report = user && user.filesystemQuota;
    if (!report || report.schemaVersion !== 1 || !Array.isArray(report.roots)) return [];
    return report.roots.filter((root) => root && (root.label === "home" || root.label === "shared"));
  }

  function quotaRoot(user, label) {
    const scope = label === "home" ? "dataset" : "user";
    return quotaRoots(user).find((root) => root.label === label && root.scope === scope) || null;
  }

  function commonRoot(common) {
    const report = common && common.storage;
    return report && report.schemaVersion === 1 && report.scope === "common" && Array.isArray(report.roots)
      ? report.roots.find((root) => root && root.label === "common" && root.path === "/common") || null : null;
  }

  function commonQuotaRoot(common) {
    const report = common && common.filesystemQuota;
    return report && report.schemaVersion === 1 && report.scope === "common" && Array.isArray(report.roots)
      ? report.roots.find((root) => root && root.label === "common" && root.path === "/common" && root.scope === "dataset") || null : null;
  }

  function sharedQuotaRoot(shared) {
    const report = shared && shared.filesystemQuota;
    return report && report.schemaVersion === 1 && report.scope === "shared" && Array.isArray(report.roots)
      ? report.roots.find((root) => root && root.label === "shared" && root.path === "/shared" && root.scope === "dataset") || null : null;
  }

  function cleanupUsername(username) {
    return typeof username === "string" && /^[a-z_][a-z0-9_-]{0,63}$/.test(username);
  }

  function validCleanupAction(action) {
    return Boolean(action && cleanupUsername(action.username) &&
      ["idle", "running", "succeeded", "busy", "failed", "no-cache"].includes(action.state));
  }

  function validCleanupSnapshot(snapshot) {
    return Boolean(snapshot && typeof snapshot.enabled === "boolean" && Array.isArray(snapshot.actions) &&
      snapshot.actions.every(validCleanupAction) && new Set(snapshot.actions.map((action) => action.username)).size === snapshot.actions.length);
  }

  function cleanupAction(snapshot, username) {
    return validCleanupSnapshot(snapshot) && cleanupUsername(username)
      ? snapshot.actions.find((action) => action.username === username) || null : null;
  }

  function cleanupCooldown(action, nowMs = Date.now()) {
    const started = action && typeof action.startedAt === "string" ? Date.parse(action.startedAt) : NaN;
    return action && action.state !== "idle" && Number.isFinite(started) && Number.isFinite(nowMs)
      ? Math.max(0, Math.ceil((started + 60000 - nowMs) / 1000)) : 0;
  }

  function cleanupAvailable(snapshot, username, demo = false, pending = false, nowMs = Date.now()) {
    const action = cleanupAction(snapshot, username);
    return Boolean(!demo && !pending && snapshot && snapshot.enabled === true && action &&
      action.state !== "running" && cleanupCooldown(action, nowMs) === 0);
  }

  function cleanupRequest(username) {
    if (!cleanupUsername(username)) return null;
    return { url: "/api/v1/cleanup", options: {
      method: "POST", credentials: "same-origin", mode: "same-origin", cache: "no-store",
      headers: { Accept: "application/json", "Content-Type": "application/json", "X-Cleanup-Intent": "uv-prune" },
      body: JSON.stringify({ username, action: "uv-prune" }),
    } };
  }

  function cleanupStateText(action) {
    const labels = {
      idle: "Ready to prune unused uv cache entries.",
      running: "Pruning unused uv cache entries…",
      succeeded: "Unused uv cache pruned. Storage accounting refreshes in the background.",
      busy: "Cache busy; cleanup skipped. Running apps were not stopped.",
      failed: "Cleanup did not complete. No apps were stopped; try again later.",
      "no-cache": "No uv cache was found for this user.",
    };
    return validCleanupAction(action) ? labels[action.state] : "Cleanup status unavailable.";
  }

  function quotaMeasurement(root, key) {
    return root && root.state === "ok" ? bytes(root[key]) : null;
  }

  function quotaUnlimited(root) {
    return Boolean(root && root.state === "ok" && root.quotaBytes === null);
  }

  function quotaLimitText(root) {
    return quotaUnlimited(root) ? "Unlimited" : formatBytes(quotaMeasurement(root, "quotaBytes"));
  }

  function quotaFree(root) {
    return quotaMeasurement(root, quotaUnlimited(root) ? "filesystemAvailableBytes" : "availableBytes");
  }

  function quotaIsStale(user, nowMs = Date.now()) {
    if (!user || user.quotaStale === true || !Number.isFinite(nowMs)) return true;
    const value = user.filesystemQuota && user.filesystemQuota.observedAt;
    const timestamp = typeof value === "string" && value.trim() ? Date.parse(value) : NaN;
    return !Number.isFinite(timestamp) || timestamp > nowMs || nowMs - timestamp > 5 * 60 * 1000;
  }

  function scanLimitText(root) {
    const labels = { entry_limit: "Entry limit reached", time_limit: "Scan time limit reached", cancelled: "Scan cancelled" };
    return root && Object.prototype.hasOwnProperty.call(labels, root.scanLimit) ? labels[root.scanLimit] : "";
  }

  function userTotals(user) {
    const measuredRoots = roots(user);
    function total(key) {
      const measured = measuredRoots.map((root) => rootMeasurement(root, key));
      const known = measured.filter((amount) => amount !== null);
      const sum = known.reduce((amount, next) => amount + next, 0);
      return known.length && Number.isSafeInteger(sum) ? sum : null;
    }
    return {
      allocatedBytes: total("allocatedBytes"),
      apparentBytes: total("apparentBytes"),
      partial: measuredRoots.length !== 2 || measuredRoots.some((root) => root.state !== "ok" || root.complete !== true ||
        rootMeasurement(root, "allocatedBytes") === null || rootMeasurement(root, "apparentBytes") === null),
      knownRoots: measuredRoots.filter((root) => rootMeasurement(root, "allocatedBytes") !== null).length,
    };
  }

  function naturalCompare(left, right) {
    return String(left || "").localeCompare(String(right || ""), undefined, { numeric: true, sensitivity: "base" });
  }

  function largestCompare(left, right, measurement) {
    const a = measurement(left);
    const b = measurement(right);
    if (a === null && b !== null) return 1;
    if (a !== null && b === null) return -1;
    return a !== null && b !== null ? b - a : 0;
  }

  function directories(parent) {
    const entries = parent && Array.isArray(parent.directories) ? parent.directories : [];
    return entries.filter((entry) => entry && typeof entry.name === "string" && typeof entry.path === "string")
      .slice().sort((a, b) => largestCompare(a, b, (entry) => bytes(entry.allocatedBytes)) || naturalCompare(a.path, b.path));
  }

  function directoryMatches(parent, query, depth = 0) {
    return directories(parent).some((entry) => entry.name.toLocaleLowerCase().includes(query) ||
      entry.path.toLocaleLowerCase().includes(query) || (depth < 6 && directoryMatches(entry, query, depth + 1)));
  }

  function matchesUser(user, query) {
    const term = String(query || "").trim().toLocaleLowerCase();
    if (!term) return true;
    const identity = [user && user.username, user && user.account && user.account.email];
    if (user && typeof user.username === "string") identity.push(`/home/${user.username}`, `/shared/${user.username}`);
    return identity.some((value) => typeof value === "string" && value.toLocaleLowerCase().includes(term)) ||
      roots(user).some((root) => String(root.path || "").toLocaleLowerCase().includes(term) || directoryMatches(root, term)) ||
      quotaRoots(user).some((root) => String(root.path || "").toLocaleLowerCase().includes(term));
  }

  function selectUsers(users, query, sortBy = "shared-directory") {
    const measurement = sortBy === "home" || sortBy === "shared-owned"
      ? (user) => quotaMeasurement(quotaRoot(user, sortBy === "home" ? "home" : "shared"), "usedBytes")
      : (user) => rootMeasurement(roots(user).find((root) => root.label === "shared"), "allocatedBytes");
    return (Array.isArray(users) ? users : []).filter((user) => user && typeof user.username === "string" && matchesUser(user, query))
      .slice().sort((a, b) => largestCompare(a, b, measurement) || naturalCompare(a.username, b.username));
  }

  function sharedDirectoryEntries(users, query = "") {
    return (Array.isArray(users) ? users : []).filter((user) => user && typeof user.username === "string" && matchesUser(user, query))
      .map((user) => ({ user, root: roots(user).find((root) => root.label === "shared" && root.path === `/shared/${user.username}`)
        || { label: "shared", path: `/shared/${user.username}`, state: "unavailable", complete: false } }))
      .sort((a, b) => largestCompare(a, b, (entry) => rootMeasurement(entry.root, "allocatedBytes")) || naturalCompare(a.user.username, b.user.username));
  }

  function largestDirectory(user) {
    const entries = roots(user).filter((root) => root.state === "ok" && root.complete === true && rootMeasurement(root, "allocatedBytes") !== null)
      .flatMap((root) => directories(root).map((entry) => ({ root, entry })));
    entries.sort((a, b) => largestCompare(a.entry, b.entry, (entry) => bytes(entry.allocatedBytes)) ||
      naturalCompare(a.entry.path, b.entry.path));
    return entries.find((item) => bytes(item.entry.allocatedBytes) !== null) || null;
  }

  function barPercent(value, total) {
    const amount = bytes(value);
    const denominator = bytes(total);
    return amount === null || denominator === null || denominator === 0 ? 0 : Math.min(100, (amount / denominator) * 100);
  }

  function validSnapshot(snapshot) {
    return Boolean(snapshot && snapshot.schemaVersion === 1 && typeof snapshot.generatedAt === "string" &&
      Number.isFinite(Date.parse(snapshot.generatedAt)) && Array.isArray(snapshot.users));
  }

  function tabFromHash(hash) {
    return hash === "#storage" ? "storage" : "capacity";
  }

  function isStale(user, nowMs = Date.now(), maxAgeMs = null) {
    const maxAge = maxAgeMs === null ? scanMaxAge(user) : maxAgeMs;
    if (!user || user.stale === true || !Number.isFinite(nowMs) || !Number.isFinite(maxAge) || maxAge <= 0) return true;
    if (hasDucIndex(user)) {
      return user.storage.roots.some((root) => {
        if (!root || root.scanner !== "duc" || !["ok", "partial"].includes(root.state) || root.scanLimit) return true;
        const timestamp = typeof root.indexedAt === "string" && root.indexedAt.trim() ? Date.parse(root.indexedAt) : NaN;
        return !Number.isFinite(timestamp) || timestamp > nowMs || nowMs - timestamp > maxAge;
      });
    }
    const values = [user.storage && user.storage.observedAt, user.lastSeenAt];
    let known = false;
    for (const value of values) {
      if (value === null || value === undefined) continue;
      const timestamp = typeof value === "string" && value.trim() ? Date.parse(value) : NaN;
      if (!Number.isFinite(timestamp) || timestamp > nowMs || nowMs - timestamp > maxAge) return true;
      known = true;
    }
    return !known;
  }

  return { bytes, formatBytes, roots, rootMeasurement, userTotals, quotaRoots, quotaRoot, quotaMeasurement,
    quotaUnlimited, quotaLimitText, quotaFree, quotaIsStale, scanLimitText, directories, selectUsers, largestDirectory,
    barPercent, validSnapshot, tabFromHash, isStale, hasDucIndex, scanMaxAge, indexObservedAt,
    validIndexProgress, indexProgress, formatElapsed, snapshotProgressRoots, storagePollInterval,
    commonRoot, commonQuotaRoot, sharedQuotaRoot, sharedDirectoryEntries, cleanupUsername,
    validCleanupAction, validCleanupSnapshot, cleanupAction, cleanupCooldown, cleanupAvailable, cleanupRequest, cleanupStateText };
});
