"use strict";

(function (global) {
  const SOURCE_PREFIX = "https://xxcancel.com/thsottiaux/status/";
  const MAX_AGE = 2 * 60 * 60 * 1000;
  const MAX_NOTICE_AGE = 72 * 60 * 60 * 1000;

  function date(value) {
    if (typeof value !== "string" || !value) return NaN;
    return Date.parse(value);
  }

  function shortText(value, limit) {
    return typeof value === "string" && value.trim() && [...value].length <= limit ? value : null;
  }

  function view(snapshot, now = Date.now()) {
    if (!snapshot || snapshot.schemaVersion !== 1 || !["ok", "pending", "unavailable"].includes(snapshot.status)) return { notices: [], delayed: false };
    const fetched = date(snapshot.lastFetchedAt);
    const delayed = snapshot.status === "unavailable" || snapshot.stale === true ||
      !Number.isFinite(fetched) || now - fetched > MAX_AGE;
    const notices = (Array.isArray(snapshot.notices) ? snapshot.notices : []).slice(0, 4).flatMap((notice) => {
      if (!notice || typeof notice !== "object") return [];
      const published = date(notice.publishedAt);
      const expires = date(notice.expiresAt);
      const reset = notice.resetAt === undefined ? null : date(notice.resetAt);
      if (!shortText(notice.id, 100) || !Number.isFinite(published) || !Number.isFinite(expires) ||
          published > now + 300000 || expires <= now || expires <= published || expires - published > MAX_NOTICE_AGE ||
          (reset !== null && (!Number.isFinite(reset) || reset <= now || reset > expires || reset <= published)) ||
          !shortText(notice.summary, 180) || !shortText(notice.timing, 160) || !shortText(notice.audience, 100)) return [];
      const sources = (Array.isArray(notice.sources) ? notice.sources : []).slice(0, 4).flatMap((source) => {
        if (!source || typeof source !== "object") return [];
        if (!/^\d{10,25}$/.test(source.id) || source.url !== SOURCE_PREFIX + source.id || !shortText(source.quote, 240)) return [];
        return [{ id: source.id, url: SOURCE_PREFIX + source.id, quote: source.quote }];
      });
      if (!sources.length) return [];
      const primary = sources.find((source) => source.id === notice.id) || sources[0];
      return [{ id: notice.id, summary: notice.summary, timing: notice.timing, audience: notice.audience, url: primary.url, sources }];
    });
    return { notices, delayed };
  }

  function start(root) {
    if (!root) return;
    let snapshot = null;
    let signature = "";
    let pending = false;
    let failed = false;
    const openDetails = new Set();

    function element(tag, className, text) {
      const node = document.createElement(tag);
      if (className) node.className = className;
      if (text !== undefined) node.textContent = text;
      return node;
    }

    function render() {
      const state = view(snapshot);
      if (failed && snapshot && snapshot.status !== "disabled") state.delayed = true;
      const nextSignature = JSON.stringify(state);
      if (nextSignature === signature) return;
      signature = nextSignature;
      const hadFocus = root.contains(document.activeElement);
      const focusKey = hadFocus ? document.activeElement.dataset.noticeFocus : null;
      root.querySelectorAll("details[data-notice-id]").forEach((details) => {
        if (details.open) openDetails.add(details.dataset.noticeId);
        else openDetails.delete(details.dataset.noticeId);
      });
      const content = [];
      state.notices.forEach((notice) => {
        const card = element("article", "reset-notice");
        const heading = element("h2", "reset-notice-heading", "Codex reset announced");
        card.append(heading, element("p", "reset-notice-summary", notice.summary));
        const timing = element("p", "reset-notice-timing", notice.timing);
        if (notice.audience && !["all", "all users", "codex users"].includes(notice.audience.toLowerCase())) {
          timing.append(document.createTextNode(" · " + notice.audience));
        }
        card.append(timing);
        const source = element("a", "reset-notice-source", "Tibo on XXCancel ↗");
        source.href = notice.url;
        source.target = "_blank";
        source.rel = "noopener noreferrer";
        source.dataset.noticeFocus = notice.id + "-source";
        const details = element("details", "reset-notice-evidence");
        details.dataset.noticeId = notice.id;
        details.open = openDetails.has(notice.id);
        const summary = element("summary", "", "Source wording");
        summary.dataset.noticeFocus = notice.id + "-evidence";
        details.append(summary);
        notice.sources.forEach((item) => {
          const quote = element("blockquote", "", item.quote);
          const link = element("a", "", "View post ↗");
          link.href = item.url;
          link.target = "_blank";
          link.rel = "noopener noreferrer";
          link.dataset.noticeFocus = notice.id + "-" + item.id;
          const paragraph = element("p", "");
          paragraph.append(link);
          details.append(quote, paragraph);
        });
        const actions = element("div", "reset-notice-actions");
        actions.append(source, details);
        card.append(actions);
        content.push(card);
      });
      if (state.delayed) content.push(element("p", "reset-notice-health", "Reset announcement checks are delayed."));
      root.replaceChildren(...content);
      root.hidden = content.length === 0;
      if (hadFocus) {
        const replacement = Array.from(root.querySelectorAll("[data-notice-focus]")).find((item) => item.dataset.noticeFocus === focusKey);
        if (replacement) replacement.focus({ preventScroll: true });
        else if (!root.hidden) root.focus({ preventScroll: true });
        else document.querySelector('.dashboard-tab[aria-selected="true"]')?.focus({ preventScroll: true });
      }
    }

    async function refresh() {
      if (pending || document.hidden) return;
      pending = true;
      const controller = new AbortController();
      const timeout = global.setTimeout(() => controller.abort(), 5000);
      try {
        const response = await global.fetch("/api/v1/notices", { signal: controller.signal, cache: "no-store" });
        // Older dashboard servers have no optional announcement feed.
        if (response.status === 404) snapshot = { schemaVersion: 1, status: "disabled" };
        else {
          if (!response.ok) throw new Error("unavailable");
          const result = await response.json();
          if (result.schemaVersion !== 1 || !Array.isArray(result.notices)) throw new Error("invalid feed");
          snapshot = result;
        }
        failed = false;
      } catch (_) {
        failed = true;
        if (!snapshot) snapshot = { schemaVersion: 1, status: "unavailable", notices: [] };
      } finally {
        global.clearTimeout(timeout);
        pending = false;
        render();
      }
    }

    refresh();
    global.setInterval(refresh, 30000);
    // Expiry remains effective even if the collector or connection stops.
    global.setInterval(render, 1000);
    document.addEventListener("visibilitychange", () => { if (!document.hidden) { render(); refresh(); } });
  }

  const api = { view, start };
  if (typeof module !== "undefined" && module.exports) module.exports = api;
  else global.ResetNotices = api;
})(typeof window !== "undefined" ? window : globalThis);
