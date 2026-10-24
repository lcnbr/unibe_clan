"use strict";

(function exposeStorageBrowser(root, factory) {
  if (typeof module === "object" && module.exports) {
    module.exports = factory(require("./storage_logic.js"));
  } else {
    root.StorageBrowser = factory(root.StorageLogic);
  }
})(typeof globalThis === "object" ? globalThis : this, function storageBrowserFactory(logic) {
  // The caller owns mounting: onNavigate requests another render, then the
  // caller replaces the old node and calls restoreFocus() after mounting it.
  function create({ onNavigate } = {}) {
    let selection = { username: null, path: "" };
    let browserRoot = null;
    let showAll = false;
    let pendingFocus = null;
    let focusedKey = null;
    let focusIntent = false;
    const openDisclosureKeys = new Set();
    const dateTimeFormatter = new Intl.DateTimeFormat(undefined, { dateStyle: "medium", timeStyle: "short" });

    function node(tag, className, text) {
      const element = document.createElement(tag);
      if (className) element.className = className;
      if (text !== undefined) element.textContent = text;
      return element;
    }

    function key(kind, username = null, path = "") {
      return JSON.stringify([kind, username, path]);
    }

    function crumbKey(username, path = "") {
      return key("breadcrumb", username, path);
    }

    function button(text, focusKey, action, label) {
      const control = node("button", "", text);
      control.type = "button";
      control.dataset.storageBrowserFocus = focusKey;
      if (label) control.setAttribute("aria-label", label);
      control.addEventListener("click", action);
      return control;
    }

    function disclosure(className, focusKey) {
      const details = node("details", className);
      details.dataset.storageDisclosureKey = focusKey;
      details.open = openDisclosureKeys.has(focusKey);
      details.addEventListener("toggle", () => {
        // A queued toggle from a replaced node must not overwrite live state.
        if (!details.isConnected) return;
        if (details.open) openDisclosureKeys.add(focusKey);
        else openDisclosureKeys.delete(focusKey);
      });
      return details;
    }

    function mobileLayout() {
      return typeof window === "object" && typeof window.matchMedia === "function" &&
        window.matchMedia("(max-width: 760px)").matches;
    }

    function captureFocus() {
      if (!browserRoot || focusIntent) return;
      const active = document.activeElement;
      if (browserRoot.contains(active)) {
        const control = active.closest("[data-storage-browser-focus]");
        pendingFocus = control && browserRoot.contains(control) ? control.dataset.storageBrowserFocus : null;
      } else if (browserRoot.isConnected || active && active !== document.body && active !== document.documentElement) {
        pendingFocus = null;
      } else {
        // Some callers remove the previous root before asking for a new one.
        // Removal can reset activeElement without dispatching a blur event.
        pendingFocus = focusedKey;
      }
    }

    function normalizePath(username, path) {
      if (typeof path !== "string") return "";
      const rootPath = `/shared/${username}`;
      if (path === rootPath) return "";
      const relative = path.startsWith(`${rootPath}/`) ? path.slice(rootPath.length + 1) : path;
      const segments = relative.split("/");
      return relative && segments.length <= 6 && segments.every((part) => part && part !== "." && part !== "..") &&
        !relative.startsWith("/") ? relative : "";
    }

    function notify() {
      if (typeof onNavigate === "function") onNavigate({ ...selection });
    }

    function navigate(username, path) {
      selection = typeof username === "string" && username
        ? { username, path: normalizePath(username, path) } : { username: null, path: "" };
      pendingFocus = crumbKey(selection.username, selection.path);
      focusIntent = true;
      notify();
    }

    function partial(root) {
      return root.state !== "ok" || root.complete !== true;
    }

    function canBrowse(root) {
      return (logic.rootMeasurement(root, "allocatedBytes") !== null || logic.rootMeasurement(root, "apparentBytes") !== null) &&
        (!partial(root) || root.scanner === "duc");
    }

    function amount(value, lowerBound) {
      const known = logic.bytes(value);
      return `${known !== null && lowerBound ? "≥ " : ""}${logic.formatBytes(known)}`;
    }

    function dated(parent, label, value, missing, compact = false) {
      const timestamp = typeof value === "string" ? Date.parse(value) : NaN;
      if (!Number.isFinite(timestamp) || new Date(timestamp).getUTCFullYear() <= 1) {
        parent.append(node("span", "", missing));
        return;
      }
      parent.append(node("span", "", `${label} `));
      const minutes = Math.floor((Date.now() - timestamp) / 60000);
      const shortDate = minutes < 0 ? "Future index date" : minutes < 1 ? "just now" : minutes < 60 ? `${minutes}m ago`
        : minutes < 1440 ? `${Math.floor(minutes / 60)}h ago` : `${Math.floor(minutes / 1440)}d ago`;
      const time = node("time", "", compact ? shortDate : dateTimeFormatter.format(new Date(timestamp)));
      time.dateTime = new Date(timestamp).toISOString();
      time.title = time.dateTime;
      if (compact) time.dataset.relativeTime = time.dateTime;
      parent.append(time);
      if (!compact) {
        const relative = node("span", "storage-browser-relative-time", shortDate);
        relative.dataset.relativeTime = time.dateTime;
        parent.append(node("span", "", " ("), relative, node("span", "", ")"));
      }
    }

    function progressMeta(root) {
      const progress = logic.indexProgress(root, Date.now());
      if (!progress) return null;
      const meta = node("p", "storage-browser-meta");
      const description = node("span", "", progress.label);
      description.setAttribute("role", "status");
      meta.append(description);
      if (progress.elapsedSeconds !== null) {
        const elapsed = node("span", "", ` · ${progress.active ? "Elapsed" : "Last active for"} `);
        const value = node("span", "", logic.formatElapsed(progress.elapsedSeconds));
        if (progress.active && progress.startedAt) value.dataset.indexElapsedStart = progress.startedAt;
        elapsed.append(value);
        meta.append(elapsed);
      }
      if (progress.files !== null) meta.append(node("span", "", ` · ${progress.files.toLocaleString()} files processed`));
      if (progress.directories !== null) meta.append(node("span", "", ` · ${progress.directories.toLocaleString()} directories visited`));
      if (progress.allocatedBytes !== null) meta.append(node("span", "", ` · ${logic.formatBytes(progress.allocatedBytes)} counted during this attempt`));
      meta.append(node("span", "", " · "));
      dated(meta, "Heartbeat", progress.updatedAt, "Heartbeat time unavailable");
      const copy = progress.active ? "Total work is unknown; no percentage or ETA is available. Counters do not replace cached sizes."
        : progress.state === "waiting" ? "Not currently scanning; waiting for a background retry."
          : progress.state === "failed" ? "This attempt failed; any previous completed index remains in use."
            : "No recent heartbeat; running status is unknown. Any previous completed index remains in use.";
      meta.append(node("span", "", ` · ${copy}`));
      return meta;
    }

    function rootState(user, root) {
      const allocated = logic.rootMeasurement(root, "allocatedBytes");
      const apparent = logic.rootMeasurement(root, "apparentBytes");
      const known = allocated !== null || apparent !== null;
      const incomplete = partial(root);
      // user.stale aggregates both roots. Judge this root independently, while
      // still noticing an old report delivery when lastSeenAt is available.
      const indexedUser = { lastSeenAt: user.lastSeenAt, storage: { ...user.storage, roots: [root] } };
      const seen = user.lastSeenAt == null ? null : Date.parse(user.lastSeenAt);
      const now = Date.now();
      const stale = logic.isStale(indexedUser, now) || seen !== null &&
        (!Number.isFinite(seen) || seen > now || now - seen > logic.scanMaxAge(indexedUser));
      const status = !known ? "Index unavailable · sizes unknown, not zero"
        : root.scanner === "duc" ? incomplete ? "Completed cached index with skipped entries · sizes are lower bounds" : "Complete cached index"
          : incomplete ? "Partial scan · sizes are lower bounds" : "Complete cached scan";
      return { known, incomplete, stale, status };
    }

    function rootMeta(user, root, detailed = false) {
      const meta = node("div", "storage-browser-meta");
      const { known, incomplete, stale, status } = rootState(user, root);
      if (detailed) meta.append(node("span", "", `${status}${known ? stale ? " · Stale index; needs refresh" : " · Fresh index" : ""} · `));
      else {
        meta.className += " storage-browser-meta-compact";
        meta.append(node("span", "visually-hidden", `${status}${known ? stale ? " · Stale index; needs refresh" : " · Fresh index" : ""}. `));
        const state = node("span", !known || stale || incomplete ? "storage-browser-state-exception" : "storage-browser-state-ok",
          !known ? "Unknown index" : stale ? "Stale index" : incomplete ? "Partial index" : "●");
        if (known && !stale && !incomplete) state.setAttribute("aria-hidden", "true");
        meta.append(state, node("span", "", " · "));
      }
      dated(meta, detailed ? root.scanner === "duc" ? "Indexed" : "Observed" : "", root.scanner === "duc" ? root.indexedAt : user.storage && user.storage.observedAt,
        root.scanner === "duc" ? "Index time unavailable" : "Scan time unavailable", !detailed);
      const limit = logic.scanLimitText(root);
      if (limit) meta.append(node("span", "", ` · ${limit}`));
      if (detailed) {
        const counts = [];
        const entries = logic.bytes(root.entries);
        const skipped = logic.bytes(root.skippedEntries);
        if (known && entries !== null) counts.push(`${entries.toLocaleString()} entries measured`);
        if (skipped !== null && skipped > 0) counts.push(`${skipped.toLocaleString()} entries skipped`);
        if (counts.length) meta.append(node("p", "storage-browser-meta", counts.join(" · ")));
        meta.append(node("p", "storage-browser-note", root.scanner === "duc"
          ? known ? "Cached traversal at the index time above; refreshes run in the background. This is not a live or atomic snapshot."
            : "No completed usable Duc index is available. A background scan may be waiting or rebuilding."
          : "Cached directory scan; refreshes run in the background."));
      }
      if (detailed) {
        const progress = progressMeta(root);
        if (progress) meta.append(progress);
      } else {
        const progress = logic.indexProgress(root, Date.now());
        if (progress) {
          const progressKey = key("index-progress", user.username, root.path);
          const activity = disclosure("storage-browser-progress", progressKey);
          activity.dataset.storageProgressKey = progressKey;
          const shortLabel = { indexing: "Indexing", exporting: "Exporting", waiting: progress.fresh ? "Waiting" : "Last wait", failed: "Failed attempt", interrupted: "Heartbeat expired" }[progress.state] || progress.label;
          const summary = node("summary");
          summary.append(node("span", "storage-progress-full", progress.label), node("span", "storage-progress-compact", shortLabel));
          summary.setAttribute("aria-label", `${shortLabel}. ${progress.label}`);
          summary.title = progress.label;
          summary.dataset.storageBrowserFocus = progressKey;
          activity.append(summary, progressMeta(root));
          meta.append(activity);
        }
      }
      return meta;
    }

    function resolve(entries) {
      if (!selection.username) return { entry: null, chain: [], notice: "" };
      const entry = entries.find(({ user }) => user.username === selection.username);
      if (!entry) {
        selection = { username: null, path: "" };
        return { entry: null, chain: [], notice: "The selected user is no longer in the matching configured users. Showing /shared." };
      }
      const requestedPath = selection.path;
      const chain = [];
      let parent = entry.root;
      if (canBrowse(parent) && requestedPath) {
        const segments = requestedPath.split("/");
        for (let depth = 0; depth < segments.length; depth++) {
          const path = segments.slice(0, depth + 1).join("/");
          const child = logic.directories(parent).find((directory) => directory.path === path && directory.name === segments[depth]);
          if (!child) break;
          chain.push(child);
          parent = child;
        }
      }
      selection.path = chain.length ? chain[chain.length - 1].path : "";
      return { entry, chain, notice: requestedPath !== selection.path
        ? "The selected directory is no longer available in this cached index. Showing its nearest retained parent." : "" };
    }

    function breadcrumbs(entry, chain) {
      const nav = node("nav", "storage-browser-breadcrumb");
      nav.setAttribute("aria-label", "Storage directory path");
      const shared = button("/shared", crumbKey(null), () => navigate(), "Browse /shared");
      if (!entry) shared.setAttribute("aria-current", "location");
      nav.append(shared);
      if (entry) {
        const username = entry.user.username;
        for (const item of [{ name: username, path: "" }, ...chain]) {
          const separator = node("span", "", "/");
          separator.setAttribute("aria-hidden", "true");
          const control = button(item.name, crumbKey(username, item.path), () => navigate(username, item.path),
            `Browse /shared/${username}${item.path ? `/${item.path}` : ""}`);
          if (item.path === selection.path) control.setAttribute("aria-current", "location");
          nav.append(separator, control);
        }
      }
      return nav;
    }

    function bar(value, denominator) {
      const track = node("span", "storage-browser-bar");
      track.setAttribute("aria-hidden", "true");
      track.hidden = logic.bytes(value) === null;
      const fill = node("span", "storage-browser-bar-fill");
      fill.style.width = `${logic.barPercent(value, denominator)}%`;
      track.append(fill);
      return track;
    }

    function table(rows, denominator, overview) {
      const table = node("table", "storage-browser-table storage-browser-desktop");
      table.setAttribute("aria-label", "Cached directory sizes");
      const head = node("thead");
      const headings = node("tr");
      for (const label of ["Directory", "Allocated", "Apparent"]) {
        const th = node("th", "", label);
        th.scope = "col";
        headings.append(th);
      }
      head.append(headings);
      const body = node("tbody");
      for (const row of rows) {
        const tr = node("tr");
        const identity = node("td");
        const control = button(`${row.name}/`, key("entry", row.username, row.path), () => navigate(row.username, row.path), `Open ${row.fullPath}`);
        control.className = "storage-browser-entry";
        control.title = row.fullPath;
        identity.append(control, bar(row.allocated, denominator));
        if (overview) identity.append(rootMeta(row.user, row.root));
        tr.append(identity, node("td", "", amount(row.allocated, row.partial)), node("td", "", amount(row.apparent, row.partial)));
        body.append(tr);
      }
      table.append(head, body);
      return table;
    }

    function mobileWarnings(row) {
      const { known, incomplete, stale } = rootState(row.user, row.root);
      const warnings = [];
      if (!known) warnings.push("Index unavailable");
      if (row.allocated === null) warnings.push("Allocated unknown");
      if (row.apparent === null) warnings.push("Apparent unknown");
      if (known && stale) warnings.push("Stale index");
      if (known && incomplete) warnings.push("Partial index · sizes are lower bounds");
      if (row.truncated) warnings.push("Some subdirectories are not retained");
      const limit = logic.scanLimitText(row.root);
      if (limit) warnings.push(limit);
      const progress = logic.indexProgress(row.root, Date.now());
      if (progress) warnings.push(progress.label);
      return warnings.join(" · ");
    }

    function mobileDirectory(row, denominator, selected = false) {
      const focusKey = key(selected ? "mobile-selected" : "mobile-entry", row.username, row.path);
      const details = disclosure("storage-browser-mobile-directory", focusKey);
      const summary = node("summary");
      summary.dataset.storageBrowserFocus = focusKey;
      summary.title = row.fullPath;
      const folder = node("span", "storage-browser-mobile-folder");
      const chevron = node("span", "storage-browser-mobile-chevron", "›");
      chevron.setAttribute("aria-hidden", "true");
      folder.append(chevron, node("span", "storage-browser-mobile-name", `${row.name}/`));
      const allocated = node("span", "storage-browser-mobile-size", amount(row.allocated, row.partial));
      allocated.append(node("span", "visually-hidden", " allocated"));
      summary.append(folder, allocated);
      const warnings = mobileWarnings(row);
      if (warnings) summary.append(node("span", "storage-browser-mobile-warning", warnings));
      if (!selected) summary.append(bar(row.allocated, denominator));
      else summary.append(node("span", "storage-browser-mobile-hint", "Directory and index details"));
      const body = node("div", "storage-browser-mobile-details");
      body.append(node("p", "storage-browser-mobile-path", row.fullPath));
      const measurements = node("dl", "storage-browser-mobile-measurements");
      for (const [label, value, exact] of [["Allocated", row.allocated, false], ["Allocated bytes", row.allocated, true],
        ["Apparent", row.apparent, false], ["Apparent bytes", row.apparent, true]]) {
        measurements.append(node("dt", "", label), node("dd", "", exact
          ? value === null ? "Unknown" : `${row.partial ? "≥ " : ""}${value.toLocaleString()}` : amount(value, row.partial)));
      }
      body.append(measurements, rootMeta(row.user, row.root, true));
      if (!selected) {
        const controls = node("div", "storage-browser-mobile-actions");
        controls.append(button("Open directory", key("mobile-open", row.username, row.path),
          () => navigate(row.username, row.path), `Open directory ${row.fullPath}`));
        body.append(controls);
      }
      details.append(summary, body);
      return details;
    }

    function mobileList(rows, denominator) {
      const list = node("div", "storage-browser-mobile storage-browser-mobile-list");
      const heading = node("div", "storage-browser-mobile-head");
      heading.setAttribute("aria-hidden", "true");
      heading.append(node("span", "", "Directory"), node("span", "", "Allocated"));
      list.append(heading);
      for (const row of rows) list.append(mobileDirectory(row, denominator));
      return list;
    }

    function render({ users = [], search = "" } = {}) {
      captureFocus();
      if (browserRoot) {
        for (const details of browserRoot.querySelectorAll("details")) {
          const focusKey = details.dataset.storageDisclosureKey;
          if (!focusKey) continue;
          // toggle is asynchronous: read the live property before replacement.
          if (details.open) openDisclosureKeys.add(focusKey);
          else openDisclosureKeys.delete(focusKey);
        }
      }
      const entries = logic.sharedDirectoryEntries(users, search);
      const { entry, chain, notice } = resolve(entries);
      const next = node("section", "storage-browser");
      next.setAttribute("aria-label", "Cached shared directory browser");
      next.append(breadcrumbs(entry, chain));
      if (notice) next.append(node("p", "storage-browser-note", notice));
      let rows;
      if (!entry) {
        rows = entries.map(({ user, root }) => ({ username: user.username, name: user.username, path: "", fullPath: root.path, user, root,
          allocated: logic.rootMeasurement(root, "allocatedBytes"), apparent: logic.rootMeasurement(root, "apparentBytes"), partial: partial(root), truncated: root.childrenTruncated }));
        next.append(node("p", "storage-browser-note storage-browser-overview-note", "Configured users, ranked by cached allocated size; unknown sizes come last. Each user has its own index date and freshness. Cached sizes exclude snapshots and are never added to physical storage totals."));
        next.append(node("p", "storage-browser-meta", `${showAll ? rows.length : Math.min(8, rows.length)} of ${rows.length} matching shared directories`));
      } else {
        const { user, root } = entry;
        const parent = chain.length ? chain[chain.length - 1] : root;
        const up = node("div", "storage-browser-controls");
        const parentPath = chain.length > 1 ? chain[chain.length - 2].path : "";
        const upButton = button("↑ Up", key("up", user.username, selection.path), () => {
          const previous = { ...selection };
          selection = chain.length ? { username: user.username, path: parentPath } : { username: null, path: "" };
          pendingFocus = key(mobileLayout() ? "mobile-entry" : "entry", previous.username, previous.path);
          focusIntent = true;
          notify();
        }, chain.length ? `Up to /shared/${user.username}${parentPath ? `/${parentPath}` : ""}` : "Up to /shared");
        up.append(upButton);
        next.append(up);
        const fullPath = `${root.path}${selection.path ? `/${selection.path}` : ""}`;
        const allocated = chain.length ? logic.bytes(parent.allocatedBytes) : logic.rootMeasurement(root, "allocatedBytes");
        const apparent = chain.length ? logic.bytes(parent.apparentBytes) : logic.rootMeasurement(root, "apparentBytes");
        const desktop = node("div", "storage-browser-desktop");
        desktop.append(node("p", "storage-browser-meta", `${fullPath} · ${amount(allocated, partial(root))} allocated · ${amount(apparent, partial(root))} apparent`), rootMeta(user, root, true));
        const mobile = node("div", "storage-browser-mobile storage-browser-mobile-selected");
        mobile.append(mobileDirectory({ username: user.username, name: parent.name || user.username, path: selection.path,
          fullPath, allocated, apparent, user, root, partial: partial(root), truncated: parent.childrenTruncated }, null, true));
        next.append(desktop, mobile);
        rows = canBrowse(root) ? logic.directories(parent).map((directory) => ({ username: user.username, name: directory.name, path: directory.path,
          fullPath: `${root.path}/${directory.path}`, user, root, allocated: logic.bytes(directory.allocatedBytes), apparent: logic.bytes(directory.apparentBytes),
          partial: partial(root), truncated: directory.childrenTruncated })) : [];
        if (!canBrowse(root)) next.append(node("p", "storage-browser-empty", allocated === null && apparent === null
          ? "No usable directory breakdown is available. Its size is unknown, not zero."
          : "This older scan stopped before completion. Its prefix is not ranked as the largest directories; a complete index is needed."));
        else if (!rows.length) next.append(node("p", "storage-browser-empty", parent.childrenTruncated
          ? "Deeper directories are not retained in this snapshot."
          : "No cached subdirectories are listed. This does not establish that the directory is empty."));
        if (parent.childrenTruncated && rows.length) next.append(node("p", "storage-browser-note", "Additional directories are not retained in this snapshot."));
        next.append(node("p", "storage-browser-note", `Only retained directories are listed, one level at a time; files are not listed and can contribute to directory totals.${partial(root) ? " Sizes are lower bounds; skipped entries can change the ranking." : ""}`));
      }
      const denominator = rows.reduce((largest, row) => row.allocated === null ? largest : Math.max(largest === null ? 0 : largest, row.allocated), null);
      const visibleRows = !entry && !showAll ? rows.slice(0, 8) : rows;
      next.append(table(visibleRows, denominator, !entry), mobileList(visibleRows, denominator));
      if (!rows.length && !entry) next.append(node("p", "storage-browser-empty", String(search || "").trim()
        ? "No shared directories match this user or directory search." : "No users are configured for directory reporting."));
      next.append(node("p", "storage-browser-note", denominator === null
        ? "Bars unavailable: no known cached allocated sizes in this view."
        : `Bars compare cached allocated sizes with the largest ${entry ? "retained directory" : "matching user directory"} in this view (${logic.formatBytes(denominator)}). These are not percentages of live ZFS storage; index dates vary between users.`));
      if (!entry && rows.length > 8) {
        const controls = node("div", "storage-browser-controls");
        const toggle = button(showAll ? "Show largest 8 directories" : `Show all ${rows.length} directories`, key("show-all"), () => {
          showAll = !showAll;
          pendingFocus = key("show-all");
          focusIntent = true;
          notify();
        });
        toggle.setAttribute("aria-expanded", String(showAll));
        controls.append(toggle);
        next.append(controls);
      }
      next.addEventListener("focusin", (event) => {
        const control = event.target.closest("[data-storage-browser-focus]");
        focusedKey = control && next.contains(control) ? control.dataset.storageBrowserFocus : null;
      });
      next.addEventListener("focusout", (event) => {
        if (!next.contains(event.relatedTarget)) focusedKey = null;
      });
      browserRoot = next;
      focusIntent = false;
      return next;
    }

    function restoreFocus() {
      if (!browserRoot || !pendingFocus || !browserRoot.isConnected) return false;
      const mobile = mobileLayout();
      const controls = [...browserRoot.querySelectorAll("[data-storage-browser-focus]")].filter((item) => {
        if (mobile ? item.closest(".storage-browser-desktop") : item.closest(".storage-browser-mobile")) return false;
        for (let parent = item.parentNode; parent && parent !== browserRoot; parent = parent.parentNode) {
          if (parent.tagName === "DETAILS" && !parent.open && !parent.children[0].contains(item)) return false;
        }
        return true;
      });
      const [kind, username, path] = JSON.parse(pendingFocus);
      if (mobile && kind === "entry") pendingFocus = key("mobile-entry", username, path);
      else if (!mobile && ["mobile-entry", "mobile-open"].includes(kind)) pendingFocus = key("entry", username, path);
      const control = controls.find((item) => item.dataset.storageBrowserFocus === pendingFocus) ||
        (mobile && kind === "mobile-open" && controls.find((item) => item.dataset.storageBrowserFocus === key("mobile-entry", username, path))) ||
        controls.find((item) => item.dataset.storageBrowserFocus === crumbKey(selection.username, selection.path));
      pendingFocus = null;
      if (!control) return false;
      control.focus({ preventScroll: true });
      return true;
    }

    return { render, navigate, restoreFocus };
  }

  return { create };
});
