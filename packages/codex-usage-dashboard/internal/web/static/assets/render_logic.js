"use strict";

(function exposeRenderLogic(root, factory) {
  const logic = factory();
  if (typeof module === "object" && module.exports) module.exports = logic;
  else root.RenderLogic = logic;
})(typeof globalThis === "object" ? globalThis : this, function renderLogicFactory() {
  // One leading render, then one trailing render of the latest state per interval.
  // Inactive views retain only a dirty bit, never a queue of old snapshots.
  function createScheduler({ render, isActive, now = Date.now, setTimer = setTimeout, clearTimer = clearTimeout, interval = 1000 }) {
    let dirty = false;
    let timer = null;
    let lastRenderAt = -Infinity;
    function cancelTimer() {
      if (timer !== null) clearTimer(timer);
      timer = null;
    }
    function flush() {
      timer = null;
      if (!dirty || !isActive()) return;
      const delay = Math.max(0, lastRenderAt + interval - now());
      if (delay > 0) {
        timer = setTimer(flush, delay);
        return;
      }
      dirty = false;
      lastRenderAt = now();
      render();
    }
    function request() {
      dirty = true;
      if (!isActive()) { cancelTimer(); return; }
      if (timer === null) flush();
    }
    function visibilityChanged() {
      if (!isActive()) cancelTimer();
      else if (dirty && timer === null) flush();
    }
    return { request, visibilityChanged, dispose: cancelTimer };
  }

  function email(account) {
    if (account && typeof account.email === "string") return account.email;
    return account && account.account && account.account.email || "";
  }
  function plan(account) {
    if (account && typeof account.planType === "string") return account.planType;
    return account && account.account && account.account.planType || "";
  }
  function chats(account, username) {
    return (account && Array.isArray(account.activeChats) ? account.activeChats : [])
      .filter((chat) => chat && chat.running === true && (!username || chat.username === username))
      .map((chat) => [chat.taskName, chat.username, chat.running]);
  }
  function user(userValue) {
    const value = userValue || {};
    return [value.username, value.role, value.state, Boolean(value.stale), value.codexVersion, value.activeChatsKnown];
  }
  function reset(account, options) {
    const value = options.activeResets && options.activeResets[account.accountKey];
    return value ? [value.windowStartedAt, value.resetsAt] : null;
  }
  function accountTableSignature(accounts, options = {}) {
    return JSON.stringify([options.sort || [], Boolean(options.localOnly), accounts.map((account) => {
      const usage = account.mainUsage && Number(account.mainUsage.windowDurationMins) === 10080 ? account.mainUsage : null;
      return [account.accountKey, email(account), plan(account), account.state, Boolean(account.stale),
        account.anchorHealth, account.anchor && account.anchor.status, Boolean(account.sourceConflict || account.conflict),
        usage && [usage.usedPercent, usage.remainingPercent], reset(account, options),
        Boolean(options.floatingWindows && options.floatingWindows[account.accountKey]), account.resetCreditsAvailable,
        account.usageCredits && [account.usageCredits.hasCredits, account.usageCredits.unlimited, account.usageCredits.balance],
        account.lifetimeTokens, (account.users || []).map((value) => [value.username, value.role, Boolean(value.stale), value.activeChatsKnown]),
        chats(account), options.observedSort ? [account.observedAt, account.lastSeenAt] : null];
    })]);
  }
  function userMappingSignature(accounts, unassigned, options = {}) {
    const users = (values) => (values || []).map((value) => [user(value), options.observedSort ? [value.lastSeenAt, value.lastGoodAt] : null]);
    return JSON.stringify([options.sort || [], Boolean(options.hideDummyUsers), Boolean(options.localOnly),
      accounts.map((account) => [account.accountKey, email(account), users(account.users), chats(account)]),
      options.localOnly ? [] : users(unassigned)]);
  }
  function timelineSignature(accounts, options = {}) {
    return JSON.stringify([options.historyVersion, options.width, Boolean(options.smallViewport), options.day,
      Boolean(options.localOnly), accounts.map((account) => [account.accountKey, email(account), Boolean(account.stale),
        reset(account, options), Boolean(account.mainUsage && Number(account.mainUsage.windowDurationMins) === 10080),
        Boolean(options.floatingWindows && options.floatingWindows[account.accountKey])])]);
  }
  function historySignature(history) {
    if (!history) return "";
    // Revisions/generatedAt are transport metadata. Active usage is shown by the
    // live account table, not the historical timeline; retaining it need not redraw.
    return JSON.stringify([history.trackingSince, history.adjustmentsTrackingSince, history.retentionDays, Boolean(history.degraded),
      (history.accounts || []).map((account) => [account.accountKey,
        account.active && [account.active.windowStartedAt, account.active.resetsAt],
        account.events || [], account.adjustments || [], account.resetPoints || []])]);
  }
  function storageSignature(snapshot) {
    if (!snapshot) return "";
    const { generatedAt, revision, ...content } = snapshot;
    return JSON.stringify(content);
  }
  return { createScheduler, accountTableSignature, userMappingSignature, timelineSignature, historySignature, storageSignature };
});
