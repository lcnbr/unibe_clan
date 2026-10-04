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
    return bytes(root[key]);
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
    return identity.some((value) => typeof value === "string" && value.toLocaleLowerCase().includes(term)) ||
      roots(user).some((root) => String(root.path || "").toLocaleLowerCase().includes(term) || directoryMatches(root, term)) ||
      quotaRoots(user).some((root) => String(root.path || "").toLocaleLowerCase().includes(term));
  }

  function selectUsers(users, query) {
    return (Array.isArray(users) ? users : []).filter((user) => user && typeof user.username === "string" && matchesUser(user, query))
      .slice().sort((a, b) => largestCompare(a, b, (user) => quotaMeasurement(quotaRoot(user, "home"), "usedBytes")) || naturalCompare(a.username, b.username));
  }

  function largestDirectory(user) {
    const entries = roots(user).filter((root) => rootMeasurement(root, "allocatedBytes") !== null)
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

  function isStale(user, nowMs = Date.now()) {
    if (!user || user.stale === true || !Number.isFinite(nowMs)) return true;
    const values = [user.storage && user.storage.observedAt, user.lastSeenAt];
    let known = false;
    for (const value of values) {
      if (value === null || value === undefined) continue;
      const timestamp = typeof value === "string" && value.trim() ? Date.parse(value) : NaN;
      if (!Number.isFinite(timestamp) || timestamp > nowMs || nowMs - timestamp > 35 * 60 * 1000) return true;
      known = true;
    }
    return !known;
  }

  return { bytes, formatBytes, roots, rootMeasurement, userTotals, quotaRoots, quotaRoot, quotaMeasurement,
    quotaUnlimited, quotaLimitText, quotaFree, quotaIsStale, scanLimitText, directories, selectUsers, largestDirectory,
    barPercent, validSnapshot, tabFromHash, isStale };
});
