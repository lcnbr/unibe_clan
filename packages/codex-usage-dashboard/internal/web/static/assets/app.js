"use strict";

const DAY_MS = 24 * 60 * 60 * 1000;
const MAIN_WEEK_MINUTES = 10080;
const DEFAULT_HISTORY_DAYS = 366;
const HISTORY_SCHEMA_VERSION = 4;
const RESET_TIMESTAMP_CHANGED = "reset_timestamp_changed";
const USED_PERCENT_DECREASED = "used_percent_decreased";

const accountsRoot = document.getElementById("accounts");
const userMappingRoot = document.getElementById("user-mapping");
const userMappingCount = document.getElementById("user-mapping-count");
const dummyUserFilter = document.getElementById("dummy-user-filter");
const timelineRoot = document.getElementById("timeline");
const trackingCopy = document.getElementById("tracking-copy");
const adjustmentDetail = document.getElementById("adjustment-detail");
const updatedAt = document.getElementById("updated-at");
const demoBanner = document.getElementById("demo-banner");
const connectionDot = document.getElementById("connection-dot");
const connectionLabel = document.getElementById("connection-label");
const screenReaderStatus = document.getElementById("screen-reader-status");
const earlierButton = document.getElementById("timeline-earlier");
const nowButton = document.getElementById("timeline-now");
const localunitarityFilter = document.getElementById("localunitarity-filter");
const sortModeButton = document.getElementById("sort-mode");
const priorityBasisGroup = document.getElementById("priority-basis");
const priorityBasisInputs = Array.from(document.querySelectorAll('input[name="priority-basis"]'));
const selectionCount = document.getElementById("selection-count");
const accountSearch = document.getElementById("account-search");
const accountInspector = document.getElementById("account-inspector");
const accountInspectorHeading = document.getElementById("account-inspector-heading");
const accountInspectorContent = document.getElementById("account-inspector-content");
const accountInspectorHome = document.getElementById("account-inspector-home");
const mobileAccountLayout = window.matchMedia("(max-width: 760px)");
const dashboardPalette = document.getElementById("dashboard-palette");
const accountColumnPicker = document.getElementById("account-column-sort");
const accountSortReverse = document.getElementById("account-sort-reverse");
const accountOptionsLabel = document.getElementById("account-options-label");
const accountOptionsCopy = document.getElementById("account-options-copy");
const accountOptionsCount = document.getElementById("account-options-count");
const accountLogic = window.AccountLogic;
const storageLogic = window.StorageLogic;
const renderLogic = window.RenderLogic;
const userMappingSection = document.getElementById("user-mapping-section");
const timelineSection = document.getElementById("timeline-section");
const clockFormatter = new Intl.DateTimeFormat(undefined, {
  weekday: "short", month: "short", day: "numeric", hour: "numeric", minute: "2-digit", timeZoneName: "short",
});
const dayFormatter = new Intl.DateTimeFormat(undefined, { weekday: "short", month: "short", day: "numeric" });
const dateTimeFormatter = new Intl.DateTimeFormat(undefined, {
  year: "numeric", month: "numeric", day: "numeric", hour: "numeric", minute: "numeric", second: "numeric",
});
const relativeTimeFormatter = new Intl.RelativeTimeFormat(undefined, { numeric: "auto" });
const integerFormatter = new Intl.NumberFormat();
const capacityTab = document.getElementById("capacity-tab");
const storageTab = document.getElementById("storage-tab");
const capacityPanel = document.getElementById("capacity-panel");
const storagePanel = document.getElementById("storage-panel");
const storageUsersRoot = document.getElementById("storage-users");
const storageCommonRoot = document.getElementById("storage-common");
const storageSharedRoot = document.getElementById("storage-shared");
const storageCount = document.getElementById("storage-count");
const storageSearch = document.getElementById("storage-search");
const storageSort = document.getElementById("storage-sort");
const storageRefresh = document.getElementById("storage-refresh");
const storageRequestStatus = document.getElementById("storage-request-status");
const storageDemoBanner = document.getElementById("storage-demo-banner");
const capacityFooter = document.getElementById("capacity-footer");
const storageFooter = document.getElementById("storage-footer");

let currentStatus = null;
let historyStatus = null;
let streamHasOpened = false;
let timelineInitialized = false;
let timelineRange = null;
let latestStatusRevision = -1;
let latestHistoryRevision = -1;
let lastAnnouncementSignature = "";
let knownAdjustmentIDs = null;
let localunitarityOnly = localunitarityFilter.checked;
let hideDummyUsers = dummyUserFilter.checked;
let sortMode = "alphabetical";
let priorityBasis = (priorityBasisInputs.find((input) => input.checked) || {}).value || "remaining";
let accountColumnSort = [];
let userColumnSort = [];
const openDisclosureKeys = new Set();
const adjustmentDetailDefault = "";
let activeDashboardTab = "capacity";
let lastAccountSignature = "";
let selectedAccountKey = "";
let preferredAccountKey = "";
let expandedMobileAccountKey = "";
let rememberedInspectorFocus = null;
let responsiveInspectorFocus = null;
let lastInspectorSignature = "";
let lastMappingSignature = "";
let lastTimelineSignature = "";
let lastHistorySignature = "";
let historyVersion = 0;
const historyByAccount = new Map();
const normalizedHistoryByAccount = new Map();
let statusRequestPending = false;
let historyRequestPending = false;
let lastStorageSignature = "";
let lastCleanupSignature = "";
let lastStorageSearch = "";
let showAllSharedDirectories = false;
let storageStatus = null;
let storageRequestPending = false;
let storageLastFetchAt = 0;
let storageLastRenderAt = 0;
const storageProgressRenderedStates = new Map();
const storageDisclosureState = new Map();
let cleanupStatus = null;
let cleanupRequestPending = false;
let cleanupLastFetchAt = 0;
let cleanupMutationRevision = 0;
let cleanupStatusUnavailable = false;
let cleanupCooldownPending = false;
const cleanupPendingUsers = new Set();
const cleanupUncertainUsers = new Set();
const cleanupErrors = new Map();
const sharedDirectoryBrowser = window.StorageBrowser.create({ onNavigate: () => renderStorage(true) });
const capacityScheduler = renderLogic.createScheduler({
  render: renderCapacity,
  isActive: () => !document.hidden && activeDashboardTab === "capacity",
  setTimer: (callback, delay) => window.setTimeout(callback, delay),
  clearTimer: (timer) => window.clearTimeout(timer),
});

function setText(element, text) {
  if (element.textContent !== String(text)) element.textContent = String(text);
}

function setData(element, key, value) {
  if (element.dataset[key] !== value) element.dataset[key] = value;
}

function formatDateTime(date) {
  return dateTimeFormatter.format(date);
}

function node(tag, className, text) {
  const element = document.createElement(tag);
  if (className) {
    element.className = className;
  }
  if (text !== undefined && text !== null) {
    element.textContent = String(text);
  }
  return element;
}

function timeNode(className, date, text) {
  const element = node("time", className, text);
  if (date) {
    element.dateTime = date.toISOString();
    element.title = formatDateTime(date);
  }
  return element;
}

function setConnection(kind, label) {
  connectionDot.className = "connection-dot";
  if (kind) {
    connectionDot.classList.add(kind);
  }
  connectionLabel.textContent = label;
  connectionDot.parentElement.dataset.connection = kind || "connecting";
  connectionDot.title = label;
}

function titleCase(value) {
  if (!value) {
    return "Unknown";
  }
  return String(value)
    .replaceAll("_", " ")
    .replaceAll("-", " ")
    .replace(/\b\w/g, (letter) => letter.toUpperCase());
}

function validDate(value, seconds = false) {
  if (value === null || value === undefined || value === "") {
    return null;
  }
  const date = new Date(seconds ? Number(value) * 1000 : value);
  return Number.isNaN(date.getTime()) ? null : date;
}

function formatClock(value, seconds = true) {
  const date = validDate(value, seconds);
  if (!date) {
    return "Reset unavailable";
  }
  return clockFormatter.format(date);
}

function formatDay(date) {
  return dayFormatter.format(date);
}

function relativeTime(value) {
  const date = validDate(value);
  if (!date || date.getUTCFullYear() <= 1) {
    return "Never";
  }
  const deltaSeconds = Math.round((date.getTime() - Date.now()) / 1000);
  const absolute = Math.abs(deltaSeconds);
  if (absolute < 8) {
    return "Just now";
  }
  if (absolute < 90) {
    return relativeTimeFormatter.format(deltaSeconds, "second");
  }
  if (absolute < 5400) {
    return relativeTimeFormatter.format(Math.round(deltaSeconds / 60), "minute");
  }
  if (absolute < 129600) {
    return relativeTimeFormatter.format(Math.round(deltaSeconds / 3600), "hour");
  }
  return relativeTimeFormatter.format(Math.round(deltaSeconds / 86400), "day");
}

function countdown(value) {
  const date = validDate(value, true);
  if (!date) {
    return "—";
  }
  let seconds = Math.max(0, Math.floor((date.getTime() - Date.now()) / 1000));
  if (seconds <= 0) {
    return "Reset due";
  }
  const days = Math.floor(seconds / 86400);
  seconds %= 86400;
  const hours = Math.floor(seconds / 3600);
  seconds %= 3600;
  const minutes = Math.floor(seconds / 60);
  if (days > 0) {
    return `${days}d ${hours}h remaining`;
  }
  if (hours > 0) {
    return `${hours}h ${minutes}m remaining`;
  }
  return `${minutes}m remaining`;
}

function canonicalMainUsage(account) {
  if (account && account.mainUsage && Number(account.mainUsage.windowDurationMins) === MAIN_WEEK_MINUTES) {
    return account.mainUsage;
  }
  return null;
}

function accountEmail(account) {
  return accountLogic.accountEmail(account);
}

function accountLabel(account) {
  return accountEmail(account) || (account && account.accountKey) || "Unknown account";
}

function accountPlan(account) {
  if (account && typeof account.planType === "string") {
    return account.planType;
  }
  return account && account.account ? String(account.account.planType || "") : "";
}

function historyFor(accountKey) {
  return historyByAccount.get(accountKey) || null;
}

function adjustmentsFor(accountKey) {
  const history = historyFor(accountKey);
  return history && Array.isArray(history.adjustments) ? history.adjustments : [];
}

function resetPointsFor(accountKey) {
  const normalized = normalizedHistoryByAccount.get(accountKey);
  return normalized ? normalized.resetPoints : [];
}

function adjustmentID(accountKey, adjustment) {
  const before = adjustment && adjustment.before ? adjustment.before : {};
  const after = adjustment && adjustment.after ? adjustment.after : {};
  return [accountKey, adjustment && adjustment.detectedAt, before.resetsAt, after.resetsAt,
    before.usedPercent, after.usedPercent].join(":");
}

function adjustmentUsageLabel(value) {
  const used = Number(value) || 0;
  return used === 0 ? "0% reported" : `approximately ${used}% used`;
}

function adjustmentDescription(adjustment, compact = false) {
  if (!adjustment || !adjustment.before || !adjustment.after) {
    return "Server adjustment details unavailable";
  }
  const reasons = Array.isArray(adjustment.reasons) ? adjustment.reasons : [];
  const parts = [];
  if (reasons.includes(RESET_TIMESTAMP_CHANGED)) {
    if (compact) {
      parts.push(`Reset ${formatClock(adjustment.before.resetsAt)} → ${formatClock(adjustment.after.resetsAt)}`);
    } else {
      parts.push(`Reset adjusted from ${formatClock(adjustment.before.resetsAt)} to ${formatClock(adjustment.after.resetsAt)}`);
    }
  }
  if (reasons.includes(USED_PERCENT_DECREASED)) {
    if (compact) {
      parts.push(`${adjustmentUsageLabel(adjustment.before.usedPercent)} → ${adjustmentUsageLabel(adjustment.after.usedPercent)}`);
    } else {
      parts.push(`Usage revised from ${adjustmentUsageLabel(adjustment.before.usedPercent)} to ${adjustmentUsageLabel(adjustment.after.usedPercent)}`);
    }
  }
  const detected = validDate(adjustment.detectedAt);
  const detectedText = detected ? formatDateTime(detected) : "an unknown time";
  if (compact) {
    return `${parts.join(" · ")} · detected ${detectedText}`;
  }
  return `${parts.join(". ")}. Detected ${detectedText}.`;
}

function showTimelineDetail(detail) {
  adjustmentDetail.textContent = detail;
  adjustmentDetail.classList.add("is-active");
}

function resetTimelineDetail() {
  adjustmentDetail.textContent = adjustmentDetailDefault;
  adjustmentDetail.classList.remove("is-active");
}

function restoreFocusedTimelineDetail() {
  const focused = document.activeElement;
  if (focused && focused.dataset && focused.dataset.timelineDetail) {
    showTimelineDetail(focused.dataset.timelineDetail);
    return;
  }
  resetTimelineDetail();
}

function configureTimelineDetailMarker(marker, detail, ariaLabel) {
  marker.dataset.timelineDetail = detail;
  marker.setAttribute("aria-label", ariaLabel);
  marker.setAttribute("aria-controls", "adjustment-detail");
  marker.addEventListener("mouseenter", () => showTimelineDetail(detail));
  marker.addEventListener("mouseleave", () => {
    if (document.activeElement !== marker) {
      restoreFocusedTimelineDetail();
    }
  });
  marker.addEventListener("focus", () => showTimelineDetail(detail));
  marker.addEventListener("blur", resetTimelineDetail);
  marker.addEventListener("click", () => showTimelineDetail(detail));
  marker.addEventListener("keydown", (event) => {
    if (event.key === "Escape") {
      event.preventDefault();
      marker.blur();
    }
  });
}

function isFloatingUnusedWindow(account, windowValue) {
  if (!windowValue || Number(windowValue.usedPercent) !== 0) {
    return false;
  }
  const observedAt = validDate(account.observedAt);
  const resetAt = validDate(windowValue.resetsAt, true);
  const duration = Number(windowValue.windowDurationMins);
  if (!observedAt || !resetAt || !Number.isFinite(duration) || duration <= 0) {
    return false;
  }
  const expectedReset = observedAt.getTime() + duration * 60 * 1000;
  return Math.abs(resetAt.getTime() - expectedReset) <= 2 * 60 * 1000;
}

function anchoredReset(account) {
  const usage = canonicalMainUsage(account);
  const history = historyFor(account.accountKey);
  if (history && history.active && (
    !usage || Number(usage.resetsAt) === Number(history.active.resetsAt)
  )) {
    return history.active;
  }
  if (!usage || !usage.resetsAt || isFloatingUnusedWindow(account, usage)) {
    return null;
  }
  const resetAt = Number(usage.resetsAt);
  const duration = Number(usage.windowDurationMins) || MAIN_WEEK_MINUTES;
  return {
    windowStartedAt: resetAt - duration * 60,
    resetsAt: resetAt,
    usedPercent: Number(usage.usedPercent) || 0,
  };
}

function mainReached(account) {
  const usage = canonicalMainUsage(account);
  return Boolean(usage && Number(usage.usedPercent) >= 100);
}

function resetCreditsAvailable(account) {
  const value = account ? account.resetCreditsAvailable : null;
  return Number.isSafeInteger(value) && value >= 0 ? value : null;
}

function remainingPercent(account) {
  const usage = canonicalMainUsage(account);
  if (!usage) {
    return null;
  }
  const reported = Number(usage.remainingPercent);
  if (usage.remainingPercent !== null && usage.remainingPercent !== undefined && Number.isFinite(reported)) {
    return Math.max(0, Math.min(100, reported));
  }
  const used = Number(usage.usedPercent);
  return Number.isFinite(used) ? Math.max(0, Math.min(100, 100 - used)) : null;
}

function priorityFacts(account) {
  const usage = canonicalMainUsage(account);
  const active = anchoredReset(account);
  const startsOnNextUse = Boolean(
    usage && !active && isFloatingUnusedWindow(account, usage),
  );
  const plan = accountPlan(account).toLowerCase();
  return {
    activePro: Boolean(account && account.state === "ok" && !account.stale && plan === "pro" && active && active.resetsAt),
    startsOnNextUse,
    resetCreditsAvailable: resetCreditsAvailable(account),
    remainingPercent: remainingPercent(account),
    nextResetAt: active && Number.isFinite(Number(active.resetsAt)) ? Number(active.resetsAt) : null,
  };
}

function displayedAccounts() {
  if (!currentStatus || !Array.isArray(currentStatus.accounts)) {
    return [];
  }
  const accounts = accountLogic.selectAccounts(currentStatus.accounts, {
    localOnly: localunitarityOnly,
    sortMode,
    priorityBasis,
  }, priorityFacts);
  const query = accountSearch.value.trim().toLowerCase();
  if (!query) return accounts;
  return accounts.filter((account) => [accountLabel(account), accountEmail(account),
    ...consumerUsers(account).map((user) => user.username),
    ...accountLogic.accountChats(account).map((chat) => chat.taskName),
  ].some((value) => String(value || "").toLowerCase().includes(query)));
}

function updateViewControls(accountCount) {
  const priorityActive = sortMode === "priority";
  setText(sortModeButton, priorityActive ? "Sort alphabetically" : "Sort by priority");
  if (priorityBasisGroup.disabled !== !priorityActive) priorityBasisGroup.disabled = !priorityActive;
  const total = currentStatus && Array.isArray(currentStatus.accounts) ? currentStatus.accounts.length : 0;
  setText(selectionCount, `Showing ${accountCount} of ${total} accounts`);
  const filterLabel = `${localunitarityOnly ? "Local Gmail" : "All accounts"} · options`;
  setText(accountOptionsCopy, filterLabel);
  setText(accountOptionsCount, localunitarityOnly ? " · 1" : "");
  accountOptionsLabel.title = filterLabel;
  accountColumnPicker.value = accountColumnSort.length ? accountColumnSort[0].key : "default";
  accountSortReverse.disabled = !accountColumnSort.length;
  setText(accountSortReverse, accountColumnSort.length && accountColumnSort[0].direction === "desc" ? "↓" : "↑");
  if (accountColumnSort.length) {
    const column = ACCOUNT_SORT_COLUMNS.find((entry) => entry.key === accountColumnSort[0].key);
    accountSortReverse.setAttribute("aria-label", `Reverse ${column ? column.label : "account"} sort, currently ${sortDirectionLabel(accountColumnSort[0].direction)}`);
  }
}

function statusPresentation(account) {
  if (account.stale) {
    return { label: "Stale", className: "warning" };
  }
  if (mainReached(account)) {
    return { label: "Limit reached", className: "error" };
  }
  if (account.state === "signed_out") {
    return { label: "Signed out", className: "warning" };
  }
  if (account.state === "api_key") {
    return { label: "API key", className: "warning" };
  }
  if (account.state === "unavailable") {
    return { label: "Unavailable", className: "error" };
  }
  return { label: "Live", className: "" };
}

function usageLabel(used) {
  return accountLogic.quotaUsageLabel(used);
}

function compactCountdown(value) {
  const date = validDate(value, true);
  if (!date) return "—";
  const minutes = Math.ceil((date.getTime() - Date.now()) / 60000);
  if (minutes <= 0) return "Due";
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor(minutes % 1440 / 60);
  return days > 0 ? `${days}d${String(hours).padStart(2, "0")}h`
    : hours > 0 ? `${hours}h${String(minutes % 60).padStart(2, "0")}m` : `${minutes}m`;
}

function appendQuotaComparison(parent, remaining, used, label) {
  const presentation = accountLogic.remainingQuotaMeter(remaining, used);
  const wrapper = node("span", `quota-display ${presentation.state || ""}`.trim());
  const filled = Math.max(0, Math.min(8, Math.round(presentation.remaining / 12.5)));
  const meter = node("span", "quota-character-meter", "━".repeat(filled) + "·".repeat(8 - filled));
  meter.setAttribute("aria-hidden", "true");
  const value = node("strong", "quota-percent", accountLogic.quotaRemainingLabel(remaining));
  wrapper.title = `${label}: ${presentation.valueText}`;
  value.setAttribute("aria-label", wrapper.title);
  const leftLabel = node("span", "quota-left-label", "left");
  leftLabel.setAttribute("aria-hidden", "true");
  wrapper.append(meter, value, leftLabel);
  parent.append(wrapper);
}

function appendRemainingMeter(parent, remaining, used, label) {
  const presentation = accountLogic.remainingQuotaMeter(remaining, used);
  const meter = node("div", "meter");
  meter.setAttribute("role", "progressbar");
  meter.setAttribute("aria-label", label);
  meter.setAttribute("aria-valuemin", "0");
  meter.setAttribute("aria-valuemax", "100");
  meter.setAttribute("aria-valuenow", String(presentation.remaining));
  meter.setAttribute("aria-valuetext", presentation.valueText);
  meter.title = presentation.valueText;
  if (presentation.state) {
    meter.classList.add(presentation.state);
  }
  const fill = node("span");
  fill.style.width = `${presentation.remaining}%`;
  meter.append(fill);
  parent.append(meter);
}

function formattedInteger(value) {
  return Number.isSafeInteger(value) && value >= 0
    ? integerFormatter.format(value)
    : "—";
}

function consumerUsers(account) {
  return accountLogic.consumerUsers(account);
}

function appendDisclosure(parent, summaryText, items, itemClass, disclosureKey) {
  const details = node("details", "cell-disclosure");
  if (disclosureKey) {
    details.dataset.disclosureKey = disclosureKey;
    details.open = accountLogic.disclosureIsOpen(openDisclosureKeys, disclosureKey);
    details.addEventListener("toggle", () => {
      accountLogic.rememberDisclosureState(openDisclosureKeys, disclosureKey, details.open);
    });
  }
  details.append(node("summary", "cell-disclosure-summary", summaryText));
  const list = node("ul", "cell-disclosure-list");
  items.forEach((item) => {
    const entry = node("li", itemClass);
    if (item && item.nodeType) entry.append(item);
    else entry.textContent = String(item);
    list.append(entry);
  });
  details.append(list);
  parent.append(details);
}

function chatDetail(account, chat, includeUsername = false) {
  const detail = node("span", "chat-detail");
  detail.dataset.chatAccount = account.accountKey;
  detail.dataset.chatUsername = chat.username || "";
  detail.dataset.chatTask = chat.taskName || "";
  detail.dataset.chatIndex = String(accountLogic.accountChats(account).indexOf(chat));
  const label = `${chat.taskName || "Untitled chat"}${includeUsername ? ` — ${chat.username || "unknown"}` : ""} — updated `;
  detail.append(document.createTextNode(label));
  const time = node("span", "chat-observed", relativeTime(chat.updatedAt));
  time.dataset.relativeTime = chat.updatedAt || "";
  detail.append(time);
  return detail;
}

function labelTableRow(row, columns) {
  Array.from(row.children).forEach((cell, index) => {
    if (columns[index]) cell.dataset.label = columns[index].label;
  });
}

function focusedSortKey(root) {
  const active = document.activeElement;
  if (!active || !root.contains(active) || !active.matches("button[data-sort-key]")) {
    return "";
  }
  return active.dataset.sortKey || "";
}

function restoreTableFocus(root, disclosureKey, sortKey) {
  if (disclosureKey) {
    const disclosure = Array.from(root.querySelectorAll("details[data-disclosure-key]"))
      .find((candidate) => candidate.dataset.disclosureKey === disclosureKey);
    const summary = disclosure && disclosure.querySelector("summary");
    if (summary) {
      summary.focus({ preventScroll: true });
      return;
    }
  }
  if (sortKey) {
    const sortButton = Array.from(root.querySelectorAll("button[data-sort-key]"))
      .find((candidate) => candidate.dataset.sortKey === sortKey);
    if (sortButton) {
      sortButton.focus({ preventScroll: true });
    }
  }
}

function sortDirectionLabel(direction) {
  return direction === "desc" ? "descending" : "ascending";
}

function sortableHeading(column, sortStack, onSort) {
  const heading = node("th", "sortable-column");
  heading.scope = "col";
  const priority = accountLogic.columnSortPriority(sortStack, column.key);
  const descriptor = priority > 0 ? sortStack[priority - 1] : null;
  const direction = descriptor ? sortDirectionLabel(descriptor.direction) : "";
  if (priority === 1) {
    heading.setAttribute("aria-sort", direction);
    heading.classList.add("is-primary-sort");
  } else if (priority > 1) {
    heading.classList.add("is-secondary-sort");
  }

  const button = node("button", "sort-header-button");
  button.type = "button";
  button.dataset.sortKey = column.key;
  button.append(node("span", "sort-header-label", column.label));
  if (priority > 0) {
    const indicatorText = accountLogic.columnSortIndicator(sortStack, column.key) + (priority === 1 ? "1" : "");
    const indicator = node("span", "sort-indicator", indicatorText);
    indicator.setAttribute("aria-hidden", "true");
    button.append(indicator);
  }

  let currentState = "not currently sorted";
  let nextAction = "Activate to make this the primary ascending sort";
  if (priority === 1) {
    currentState = `primary sort, ${direction}`;
    nextAction = `Activate to change to ${descriptor.direction === "desc" ? "ascending" : "descending"}`;
  } else if (priority > 1) {
    currentState = `sort priority ${priority}, ${direction}`;
    nextAction = `Activate to make this the primary sort and retain its ${direction} direction`;
  }
  button.setAttribute("aria-label", `${column.label}, ${currentState}. ${nextAction}.`);
  button.title = [column.help, `${currentState}. ${nextAction}.`].filter(Boolean).join(" ");
  button.addEventListener("click", () => onSort(column.key));
  heading.append(button);
  return heading;
}

function columnSortAnnouncement(tableLabel, columns, sortStack) {
  const labels = new Map(columns.map((column) => [column.key, column.label]));
  const description = sortStack.map((descriptor, index) =>
    `${index === 0 ? "first" : `then ${index + 1}`}: ${labels.get(descriptor.key) || descriptor.key} ${sortDirectionLabel(descriptor.direction)}`,
  ).join("; ");
  return `${tableLabel} sorted ${description}.`;
}

const ACCOUNT_SORT_COLUMNS = [
  { key: "account", label: "Account" },
  { key: "remaining", label: "Week left", help: "Approximate remaining main weekly quota; the exact reported usage is available in account details" },
  { key: "reset", label: "Reset" },
  { key: "credits", label: "Resets", help: "Earned Codex quota-reset credits, separate from the usage-credit balance" },
  { key: "usageCredits", label: "Usage credits", help: "Reported remaining usage-credit balance, separate from earned quota-reset credits" },
  { key: "lifetime", label: "Tokens", help: "Lifetime token usage across all Codex models for this account" },
  { key: "users", label: "Users" },
  { key: "chats", label: "Chats", help: "Observed active Codex chats; unavailable coverage remains unknown" },
];

const USER_SORT_COLUMNS = [
  { key: "username", label: "Linux user" },
  { key: "account", label: "OpenAI account" },
  { key: "role", label: "Role" },
  { key: "version", label: "Codex version", help: "Last observed Codex CLI version for this Linux user" },
  { key: "chats", label: "Active chats" },
  { key: "state", label: "State" },
  { key: "observed", label: "Observed" },
];

function finiteNumber(value) {
  if (value === null || value === undefined || value === "") {
    return null;
  }
  const number = Number(value);
  return Number.isFinite(number) ? number : null;
}

function naturalCompare(left, right) {
  return String(left || "").localeCompare(String(right || ""), undefined, {
    numeric: true,
    sensitivity: "base",
  });
}

function accountSortFallback(left, right) {
  return naturalCompare(left && left.accountKey, right && right.accountKey);
}

function userSortFallback(left, right) {
  const usernameDifference = naturalCompare(left && left.user && left.user.username, right && right.user && right.user.username);
  if (usernameDifference !== 0) {
    return usernameDifference;
  }
  return naturalCompare(left && left.account && left.account.accountKey, right && right.account && right.account.accountKey);
}

function accountColumnValue(account, key) {
  const usage = canonicalMainUsage(account);
  const reset = anchoredReset(account);
  const chatStatus = accountLogic.accountChatStatus(account);
  switch (key) {
    case "account": return accountLabel(account);
    case "plan": return accountPlan(account) || null;
    case "usage": return usage ? finiteNumber(usage.usedPercent) : null;
    case "remaining": return remainingPercent(account);
    case "reset": return reset ? finiteNumber(reset.resetsAt) : null;
    case "credits": return resetCreditsAvailable(account);
    case "usageCredits": return accountLogic.usageCreditsSortValue(account);
    case "lifetime": return finiteNumber(account && account.lifetimeTokens);
    case "users": return consumerUsers(account).length;
    case "chats": return chatStatus.kind === "unknown" || chatStatus.kind === "not-applicable"
      ? null
      : chatStatus.chats.length;
    case "state": return statusPresentation(account).label;
    case "observed": return accountLogic.observedTimestamp(
      account && account.observedAt,
      account && account.lastSeenAt,
    );
    default: return null;
  }
}

function userColumnValue(row, key) {
  const user = row.user || {};
  const chatStatus = accountLogic.userChatStatus(row.assigned ? row.account : null, user);
  switch (key) {
    case "username": return user.username || null;
    case "account": return row.assigned ? accountLabel(row.account) : null;
    case "role": return user.role || "consumer";
    case "version": {
      const version = accountLogic.codexVersion(user);
      return version === "—" ? null : version;
    }
    case "chats": return chatStatus.kind === "unknown" || chatStatus.kind === "not-applicable"
      ? null
      : chatStatus.chats.length;
    case "state": return userStatusPresentation(user).label;
    case "observed": return accountLogic.observedTimestamp(user.lastSeenAt, user.lastGoodAt);
    default: return null;
  }
}

function anchorStatus(account) {
  const anchor = account && account.anchor ? account.anchor : null;
  const status = anchor && anchor.status ? anchor.status : account && account.anchorHealth;
  if (!status) {
    return null;
  }
  const normalized = String(status).toLowerCase();
  const labels = {
    ok: "Anchor OK",
    stale: "Anchor stale",
    signed_out: "Anchor signed out",
    wrong_account: "Wrong anchor account",
    unavailable: "Anchor unavailable",
  };
  return {
    label: labels[normalized] || `Anchor ${titleCase(normalized)}`,
    className: normalized === "ok" ? "" : (normalized === "stale" ? "warning" : "error"),
  };
}

function renderAccountSummary(accounts) {
  // A details "toggle" event is asynchronous. Capture the live DOM property
  // before replacing the table so a simultaneous SSE refresh cannot fold a
  // disclosure between the user's click and that queued event.
  const focusedDisclosureKey = accountLogic.focusedDisclosureKey(document.activeElement);
  const focusedHeaderKey = focusedSortKey(accountsRoot);
  const focusedAccountKey = document.activeElement && document.activeElement.dataset.accountSelect;
  accountLogic.snapshotDisclosureStates(
    openDisclosureKeys,
    accountsRoot.querySelectorAll("details[data-disclosure-key]"),
  );
  const sortedAccounts = accountColumnSort.length === 0
    ? accounts
    : accountLogic.sortRowsByColumns(accounts, accountColumnSort, accountColumnValue, accountSortFallback);
  if (!preferredAccountKey || !currentStatus.accounts.some((account) => account.accountKey === preferredAccountKey)) {
    preferredAccountKey = sortedAccounts.length ? sortedAccounts[0].accountKey : "";
  }
  selectedAccountKey = sortedAccounts.some((account) => account.accountKey === preferredAccountKey)
    ? preferredAccountKey : sortedAccounts.length ? sortedAccounts[0].accountKey : "";
  const table = node("table", "account-table");
  const caption = node("caption", "visually-hidden", "Main weekly Codex usage and remaining usage credits by OpenAI account");
  const head = node("thead");
  const headingRow = node("tr");
  ACCOUNT_SORT_COLUMNS.forEach((column) => {
    headingRow.append(sortableHeading(column, accountColumnSort, (key) => {
      accountColumnSort = accountLogic.nextColumnSort(accountColumnSort, key);
      renderCapacity();
      screenReaderStatus.textContent = columnSortAnnouncement("Account overview", ACCOUNT_SORT_COLUMNS, accountColumnSort);
    }));
  });
  head.append(headingRow);

  const body = node("tbody");
  sortedAccounts.forEach((account) => {
    const row = node("tr");
    row.dataset.accountKey = account.accountKey;
    row.dataset.selected = String(account.accountKey === selectedAccountKey);
    if (account.stale) {
      row.classList.add("is-stale");
    }
    if (mainReached(account)) {
      row.classList.add("is-reached");
    }

    const identityCell = node("th", "account-identity");
    identityCell.scope = "row";
    const identityInner = node("span", "account-identity-inner");
    const identity = node("span", "identity-copy");
    const email = accountEmail(account) || "Unknown account";
    const emailNode = node("button", "account-email account-select-button");
    emailNode.append(node("span", "account-email-desktop", email),
      node("span", "account-email-mobile", accountLogic.matchesLocalunitarityAccount(account) ? email.slice(0, -10) : email));
    emailNode.type = "button";
    emailNode.dataset.accountSelect = account.accountKey;
    emailNode.setAttribute("aria-pressed", String(account.accountKey === selectedAccountKey));
    emailNode.setAttribute("aria-controls", "account-inspector");
    emailNode.setAttribute("aria-label", `Inspect ${email}`);
    if (mobileAccountLayout.matches) emailNode.setAttribute("aria-expanded", String(expandedMobileAccountKey === account.accountKey && selectedAccountKey === account.accountKey));
    emailNode.addEventListener("click", () => selectAccount(account.accountKey, true, true));
    emailNode.title = email;
    identity.append(emailNode);
    const anchor = anchorStatus(account);
    if (anchor && anchor.className) {
      identity.append(node("span", `anchor-health ${anchor.className}`.trim(), anchor.label));
    }
    if (account.sourceConflict || account.conflict) {
      const conflict = node("span", "source-conflict", "Source mismatch");
      conflict.title = "Fresh collectors for this account reported different quota or credit data; the canonical source is shown";
      identity.append(conflict);
    }
    const presentation = statusPresentation(account);
    if (presentation.className) identity.append(node("span", `status-pill ${presentation.className}`, presentation.label));
    identityInner.append(identity);
    identityCell.append(identityInner);
    row.append(identityCell);

    const usage = canonicalMainUsage(account);
    const remainingCell = node("td", "remaining-cell");
    const remaining = remainingPercent(account);
    if (remaining === null) {
      remainingCell.append(node("span", "unavailable-value", "—"));
    } else {
      appendQuotaComparison(remainingCell, remaining, usage && usage.usedPercent, `Remaining weekly quota for ${email}`);
    }
    const rowReset = anchoredReset(account);
    const mobileReset = node("span", "account-row-reset", rowReset && rowReset.resetsAt
      ? compactCountdown(rowReset.resetsAt) : usage && isFloatingUnusedWindow(account, usage) ? "On use" : "—");
    if (rowReset && rowReset.resetsAt) mobileReset.dataset.compactCountdown = String(rowReset.resetsAt);
    remainingCell.append(mobileReset);
    row.append(remainingCell);

    const resetCell = node("td", "reset-cell");
    const active = anchoredReset(account);
    if (active && active.resetsAt) {
      const resetDate = validDate(active.resetsAt, true);
      const value = timeNode("reset-clock", resetDate, compactCountdown(active.resetsAt));
      value.title = formatClock(active.resetsAt);
      value.dataset.compactCountdown = String(active.resetsAt);
      resetCell.append(value);
    } else if (usage && isFloatingUnusedWindow(account, usage)) {
      resetCell.append(
        node("strong", "idle-window", "On use"),
      );
    } else {
      resetCell.append(node("span", "unavailable-value", "—"));
    }
    row.append(resetCell);

    const creditsCell = node("td", "reset-credits-cell");
    const availableCredits = resetCreditsAvailable(account);
    if (availableCredits === null) {
      const unavailable = node("span", "unavailable-value", "—");
      unavailable.title = "OpenAI did not report a reset-credit count";
      creditsCell.append(unavailable);
    } else {
      const value = node("strong", "reset-credits-value", availableCredits);
      value.title = `${availableCredits} earned Codex reset credit${availableCredits === 1 ? "" : "s"} available`;
      value.setAttribute("aria-label", value.title);
      creditsCell.append(value);
    }
    row.append(creditsCell);

    const usageCreditsCell = node("td", "usage-credits-cell");
    const usageCredits = accountLogic.usageCreditsPresentation(account);
    const usageCreditsValue = node("span", usageCredits.kind === "unknown" ? "unavailable-value" : "usage-credits-value");
    const compactCredits = node("span", "usage-credits-compact", accountLogic.compactUsageCredits(account));
    compactCredits.setAttribute("aria-hidden", "true");
    usageCreditsValue.append(node("span", "usage-credits-exact", usageCredits.label), compactCredits);
    usageCreditsValue.title = usageCredits.detail;
    usageCreditsValue.setAttribute("aria-label", usageCredits.kind === "balance"
      ? `${usageCredits.label} usage credits remaining, as reported by OpenAI` : usageCredits.detail);
    usageCreditsCell.append(usageCreditsValue);
    row.append(usageCreditsCell);

    const lifetimeCell = node("td", "lifetime-cell");
    const lifetime = accountLogic.compactTokenCount(account.lifetimeTokens);
    const lifetimeExact = formattedInteger(account.lifetimeTokens);
    const lifetimeValue = node("span", lifetime === "—" ? "unavailable-value" : "lifetime-value", lifetime);
    lifetimeValue.title = lifetime === "—"
      ? "OpenAI did not report lifetime token usage"
      : `${lifetimeExact} lifetime Codex tokens across all models`;
    if (lifetime !== "—") {
      lifetimeValue.setAttribute("aria-label", lifetimeValue.title);
    }
    lifetimeCell.append(lifetimeValue);
    row.append(lifetimeCell);

    const usersCell = node("td", "users-cell");
    const users = consumerUsers(account);
    const usersValue = node("span", "account-user-count", String(users.length));
    usersValue.title = users.length ? `Observed Linux users: ${users.map((user) => user.username).join(", ")}`
      : "No consumer Linux users are currently mapped to this account";
    usersCell.append(usersValue);
    row.append(usersCell);

    const chatsCell = node("td", "chats-cell");
    const chatStatus = accountLogic.accountChatStatus(account);
    if (chatStatus.kind === "active") {
      const partialCoverage = users.some((user) => user.activeChatsKnown !== true);
      const active = node("span", "chat-coverage", `${partialCoverage ? "≥" : ""}${chatStatus.chats.length}`);
      active.title = `${chatStatus.chats.length} observed active Codex chats${partialCoverage ? "; some users have not reported coverage" : ""}. Select the account for tasks.`;
      chatsCell.append(active);
    } else if (chatStatus.kind === "unknown") {
      const unknown = node("span", "chat-coverage unknown", "?");
      unknown.append(node("span", "visually-hidden", " Unknown active-chat coverage"));
      unknown.title = "At least one consumer did not report active-chat coverage";
      chatsCell.append(unknown);
    } else if (chatStatus.kind === "empty") {
      chatsCell.append(node("span", "chat-coverage", "0"));
    } else {
      const unavailable = node("span", "unavailable-value", "—");
      unavailable.title = "No consumer users are mapped to this account";
      chatsCell.append(unavailable);
    }
    row.append(chatsCell);

    labelTableRow(row, ACCOUNT_SORT_COLUMNS);
    Array.from(row.children).forEach((cell, index) => { cell.dataset.shortLabel = ["Account", "left", "reset", "rc", "credits", "tokens", "users", "chats"][index]; });
    body.append(row);
    if (account.accountKey === selectedAccountKey && account.accountKey === expandedMobileAccountKey) {
      const detailRow = node("tr", "account-inspector-row");
      const detailCell = node("td", "account-inspector-cell");
      detailCell.colSpan = ACCOUNT_SORT_COLUMNS.length;
      detailRow.append(detailCell);
      body.append(detailRow);
    }
  });

  if (accounts.length === 0) {
    const emptyRow = node("tr", "empty-row");
    const emptyCell = node("td", "empty-cell", accountSearch.value.trim()
      ? "No accounts match this account, user or task filter" : localunitarityOnly
        ? "No matching localunitarity Gmail accounts" : "No accounts available");
    emptyCell.colSpan = ACCOUNT_SORT_COLUMNS.length;
    emptyRow.append(emptyCell);
    body.append(emptyRow);
  }

  const foot = node("tfoot");
  const totalRow = node("tr", "account-total-row");
  const totalLabel = node("th", "lifetime-total-label", "Total lifetime tokens");
  totalLabel.scope = "row";
  totalLabel.colSpan = ACCOUNT_SORT_COLUMNS.findIndex((column) => column.key === "lifetime");
  const totalCell = node("td", "lifetime-total-cell");
  totalCell.dataset.label = "Total lifetime tokens";
  const lifetimeTotal = accountLogic.totalLifetimeTokens(accounts);
  const totalDisplay = accountLogic.compactTokenCount(lifetimeTotal);
  const totalValue = node("strong", totalDisplay === "—" ? "unavailable-value" : "lifetime-total-value", totalDisplay);
  totalValue.title = totalDisplay === "—"
    ? "No displayed account reported lifetime token usage"
    : `${formattedInteger(lifetimeTotal)} total lifetime Codex tokens across the displayed accounts`;
  if (totalDisplay !== "—") {
    totalValue.setAttribute("aria-label", totalValue.title);
  }
  totalCell.append(totalValue);
  const totalRemainder = node("td", "lifetime-total-remainder");
  totalRemainder.colSpan = ACCOUNT_SORT_COLUMNS.length - ACCOUNT_SORT_COLUMNS.findIndex((column) => column.key === "lifetime") - 1;
  totalRow.append(totalLabel, totalCell, totalRemainder);
  foot.append(totalRow);

  table.append(caption, head, body, foot);
  accountsRoot.replaceChildren(table);
  mountAccountInspector();
  accountsRoot.setAttribute("aria-busy", "false");
  restoreTableFocus(accountsRoot, focusedDisclosureKey, focusedHeaderKey);
  if (focusedAccountKey) {
    const target = Array.from(accountsRoot.querySelectorAll("button[data-account-select]"))
      .find((button) => button.dataset.accountSelect === focusedAccountKey)
      || accountsRoot.querySelector('button[aria-pressed="true"]');
    if (target) target.focus({ preventScroll: true });
  }
}

function mountAccountInspector() {
  const target = mobileAccountLayout.matches && accountsRoot.querySelector(".account-inspector-cell") || accountInspectorHome;
  if (accountInspector.parentElement !== target) target.append(accountInspector);
}

function accountInspectorFocus() {
  const focused = document.activeElement;
  if (!accountInspector.contains(focused)) return null;
  if (focused.dataset.inspectAccount) return { account: focused.dataset.inspectAccount, user: focused.dataset.inspectUser || "" };
  const disclosure = accountLogic.focusedDisclosureKey(focused);
  return disclosure ? { disclosure } : null;
}

function restoreAccountInspectorFocus(saved) {
  if (!saved || !accountInspector.getClientRects().length) return;
  const target = saved.account
    ? Array.from(accountInspector.querySelectorAll("button[data-inspect-account]"))
      .find((button) => button.dataset.inspectAccount === saved.account && (button.dataset.inspectUser || "") === saved.user)
    : Array.from(accountInspector.querySelectorAll("details[data-disclosure-key]"))
      .find((details) => details.dataset.disclosureKey === saved.disclosure)?.querySelector("summary");
  if (target) target.focus({ preventScroll: true });
}

function selectAccount(accountKey, focus = false, toggleDetails = false) {
  const account = currentStatus && currentStatus.accounts.find((candidate) => candidate.accountKey === accountKey);
  if (!account) return;
  if (mobileAccountLayout.matches && (toggleDetails || expandedMobileAccountKey)) {
    expandedMobileAccountKey = toggleDetails && expandedMobileAccountKey === accountKey ? "" : accountKey;
  }
  if (!displayedAccounts().some((candidate) => candidate.accountKey === accountKey)) {
    accountSearch.value = "";
    if (localunitarityOnly && !accountLogic.matchesLocalunitarityAccount(account)) {
      localunitarityOnly = false;
      localunitarityFilter.checked = false;
    }
  }
  selectedAccountKey = accountKey;
  preferredAccountKey = accountKey;
  lastAccountSignature = "";
  lastInspectorSignature = "";
  renderCapacity();
  if (focus) {
    const button = Array.from(accountsRoot.querySelectorAll("button[data-account-select]"))
      .find((candidate) => candidate.dataset.accountSelect === accountKey);
    if (button) {
      button.focus({ preventScroll: true });
      button.scrollIntoView({ block: "nearest", behavior: "auto" });
    }
  }
  screenReaderStatus.textContent = mobileAccountLayout.matches && expandedMobileAccountKey !== accountKey
    ? `Selected ${accountLabel(account)}. Details collapsed.`
    : `Selected ${accountLabel(account)}. Account details show observed Linux users and active Codex chats.`;
}

accountInspector.addEventListener("focusin", () => { rememberedInspectorFocus = accountInspectorFocus(); });
document.addEventListener("focusin", (event) => {
  if (event.target !== document.body && !accountInspector.contains(event.target)) rememberedInspectorFocus = null;
});
document.addEventListener("pointerdown", (event) => {
  if (!accountInspector.contains(event.target)) rememberedInspectorFocus = null;
});

mobileAccountLayout.addEventListener("change", () => {
  // The new media rule can hide the desktop home and blur its controls
  // before this change event runs. Keep the key observed on focusin.
  responsiveInspectorFocus = accountInspectorFocus() || rememberedInspectorFocus;
  if (mobileAccountLayout.matches && expandedMobileAccountKey) expandedMobileAccountKey = selectedAccountKey;
  lastAccountSignature = "";
  lastInspectorSignature = "";
  renderCapacity();
  responsiveInspectorFocus = null;
});

function renderAccountInspector(accounts) {
  const account = accounts.find((candidate) => candidate.accountKey === selectedAccountKey);
  accountInspector.hidden = !account;
  if (!account) {
    accountInspectorContent.replaceChildren();
    return;
  }
  const focused = document.activeElement;
  const focusedOther = focused && accountInspector.contains(focused) && focused.dataset.inspectAccount;
  const focusedDisclosure = accountLogic.focusedDisclosureKey(focused);
  accountLogic.snapshotDisclosureStates(openDisclosureKeys, accountInspector.querySelectorAll("details[data-disclosure-key]"));
  const fragment = document.createDocumentFragment();
  const advanced = node("details", "account-inspector-advanced");
  const advancedKey = `${account.accountKey}:inspector:metadata`;
  advanced.dataset.disclosureKey = advancedKey;
  advanced.open = accountLogic.disclosureIsOpen(openDisclosureKeys, advancedKey);
  advanced.addEventListener("toggle", () => accountLogic.rememberDisclosureState(openDisclosureKeys, advancedKey, advanced.open));
  advanced.append(node("summary", "", "Account details"));
  const advancedContent = node("div", "account-inspector-advanced-content");
  const metadata = node("div", "account-inspector-meta");
  const metric = (label, value) => {
    const item = node("span");
    item.append(`${label} `, node("strong", "", value));
    metadata.append(item);
  };
  metric("Account", accountEmail(account) || "Unknown");
  metric("Plan", titleCase(accountPlan(account)) || "Unknown");
  const usage = canonicalMainUsage(account);
  const remaining = remainingPercent(account);
  metric("Week left", remaining === null ? "Not reported" : `${accountLogic.quotaRemainingLabel(remaining)} left`);
  const activeReset = anchoredReset(account);
  if (activeReset && activeReset.resetsAt) metric("Next reset", formatClock(activeReset.resetsAt));
  else if (usage && isFloatingUnusedWindow(account, usage)) metric("Next reset", "Starts on next use");
  else metric("Next reset", "Not reported");
  const anchor = anchorStatus(account);
  if (anchor) metric("Tracker", anchor.label);
  metric("State", statusPresentation(account).label);
  const observedValue = accountLogic.observedTimestamp(account.observedAt, account.lastSeenAt);
  const observed = node("span", "account-inspector-observed", "Observed ");
  const observedTime = node("span", "", relativeTime(observedValue));
  observedTime.dataset.accountObserved = account.accountKey;
  observedTime.dataset.relativeTime = observedValue === null ? "" : new Date(observedValue).toISOString();
  observedTime.title = observedValue === null ? "No account observation" : formatClock(observedValue, false);
  observed.append(observedTime);
  metadata.append(observed);
  advancedContent.append(metadata);
  const balance = accountLogic.usageCreditsPresentation(account);
  const exactBalance = node("p", "account-inspector-balance");
  exactBalance.append("Credits ", node("strong", "", balance.label));
  fragment.append(exactBalance);
  const balanceCopy = balance.kind === "balance" ? `${balance.label} usage credits remaining, as reported by OpenAI` : balance.detail;
  const notes = node("p", "account-inspector-notes", `${balanceCopy}${/[.!?]$/.test(balanceCopy) ? "" : "."}`);
  notes.title = balance.detail;
  const resetCredits = resetCreditsAvailable(account);
  notes.append(` Earned reset credits: ${resetCredits === null ? "not reported" : resetCredits}.`);
  const lifetime = formattedInteger(account.lifetimeTokens);
  if (lifetime !== "—") notes.append(` Lifetime: ${lifetime} Codex tokens for the account.`);
  advancedContent.append(notes);
  const versions = node("div", "account-inspector-versions");
  const list = node("div", "account-activity-list");
  const consumers = consumerUsers(account);
  const chats = accountLogic.accountChats(account);
  const knownUsernames = new Set(consumers.map((user) => user.username));
  consumers.forEach((user) => {
    const row = node("div", "account-activity-row");
    const userIdentity = node("span", "account-activity-user", user.username || "Unknown Linux user");
    if (user.stale) userIdentity.append(node("span", "warning", " · stale"));
    const version = accountLogic.codexVersion(user);
    versions.append(node("p", "account-inspector-notes", `${user.username || "Unknown Linux user"} · ${version === "—" ? "Version unknown" : `Codex ${version}`}`));
    const coverage = accountLogic.userChatStatus(account, user);
    const count = node("span", `account-activity-count${coverage.kind === "unknown" ? " warning" : ""}`,
      coverage.kind === "unknown" ? "Activity unknown" : `${coverage.chats.length} active`);
    count.title = coverage.kind === "unknown" ? "This user has not reported active-chat coverage" : "Observed active Codex chats";
    const links = node("span", "account-activity-links");
    const otherAccounts = currentStatus.accounts.filter((other) => other.accountKey !== account.accountKey &&
      consumerUsers(other).some((candidate) => candidate.username === user.username));
    otherAccounts.forEach((other, index) => {
      if (index === 0) links.append("Also ");
      else links.append(" / ");
      const button = node("button", "quiet-button account-link", accountLabel(other));
      button.type = "button";
      button.dataset.inspectAccount = other.accountKey;
      button.dataset.inspectUser = user.username || "";
      button.setAttribute("aria-label", `${user.username} is also observed on ${accountLabel(other)}. Inspect account.`);
      button.addEventListener("click", () => selectAccount(other.accountKey, true));
      links.append(button);
    });
    row.append(userIdentity);
    if (!coverage.chats.length) row.append(count);
    if (links.childNodes.length) row.append(links);
    if (coverage.chats.length) {
      const tasks = node("div", "account-activity-tasks");
      appendDisclosure(tasks, `${user.activeChatsKnown !== true ? "≥" : ""}${coverage.chats.length} active task${coverage.chats.length === 1 ? "" : "s"}`,
        coverage.chats.map((chat) => chatDetail(account, chat)), "chat-list-item", `${accountLogic.userChatDisclosureKey(account, user)}:inspector`);
      row.append(tasks);
    }
    list.append(row);
  });
  const unmapped = chats.filter((chat) => !knownUsernames.has(chat.username));
  if (unmapped.length) {
    const row = node("div", "account-activity-row account-activity-unattributed");
    row.append(node("span", "account-activity-user warning", "Unmapped activity"),
      node("span", "account-activity-source", "No matching current Linux user"),
      node("span", "account-activity-count", `${unmapped.length} active`));
    const tasks = node("div", "account-activity-tasks");
    appendDisclosure(tasks, "Observed tasks", unmapped.map((chat) => chatDetail(account, chat, true)),
      "chat-list-item", `${account.accountKey}:inspector:unmapped`);
    row.append(tasks);
    list.append(row);
  }
  if (!consumers.length && !unmapped.length) list.append(node("p", "account-inspector-notes", "No observed Linux users."));
  fragment.append(list);
  advancedContent.append(versions);
  const coverageMissing = consumers.filter((user) => user.activeChatsKnown !== true);
  if (coverageMissing.length) advancedContent.append(node("p", "account-inspector-notes warning", `Chat coverage is unavailable for ${coverageMissing.map((user) => user.username).join(", ")}. Observed active chats are a minimum, not a complete inventory.`));
  advancedContent.append(node("p", "account-inspector-notes", "Users here are Linux usernames. Activity reports do not identify individual people or distinguish T3 from other Codex clients."));
  advanced.append(advancedContent);
  fragment.append(advanced);
  accountInspectorHeading.textContent = `Selected / ${accountLabel(account)}`;
  accountInspectorContent.replaceChildren(fragment);
  restoreTableFocus(accountInspectorContent, focusedDisclosure, "");
  if (focusedOther) {
    const target = Array.from(accountInspector.querySelectorAll("button[data-inspect-account]"))
      .find((button) => button.dataset.inspectAccount === focusedOther);
    if (target) target.focus({ preventScroll: true });
    else accountsRoot.querySelector('button[aria-pressed="true"]')?.focus({ preventScroll: true });
  }
}

function userStatusPresentation(user) {
  if (user && user.stale) {
    return { label: "Stale", className: "warning" };
  }
  if (user && user.state === "signed_out") {
    return { label: "Signed out", className: "warning" };
  }
  if (user && user.state === "api_key") {
    return { label: "API key", className: "warning" };
  }
  if (user && user.state === "unavailable") {
    return { label: "Unavailable", className: "error" };
  }
  return { label: "Live", className: "" };
}

function renderUserMapping(accounts) {
  // Preserve native details state across the frequent whole-table SSE render,
  // including the interval between a click and its queued toggle event.
  const focusedDisclosureKey = accountLogic.focusedDisclosureKey(document.activeElement);
  const focusedHeaderKey = focusedSortKey(userMappingRoot);
  accountLogic.snapshotDisclosureStates(
    openDisclosureKeys,
    userMappingRoot.querySelectorAll("details[data-disclosure-key]"),
  );
  const unassigned = currentStatus && Array.isArray(currentStatus.unassignedUsers)
    ? currentStatus.unassignedUsers
    : [];
  // An unassigned user has no account identity against which the account
  // filter can match, so it appears only in the unfiltered roster.
  const allRows = accountLogic.userAccountRows(accounts, unassigned, !localunitarityOnly);
  const unsortedRows = hideDummyUsers
    ? allRows.filter((row) => !accountLogic.isDummyUsername(row && row.user && row.user.username))
    : allRows;
  const rows = userColumnSort.length === 0
    ? unsortedRows
    : accountLogic.sortRowsByColumns(unsortedRows, userColumnSort, userColumnValue, userSortFallback);
  const table = node("table", "user-mapping-table");
  const caption = node("caption", "visually-hidden", "Linux users and their current OpenAI account mapping");
  const head = node("thead");
  const headingRow = node("tr");
  USER_SORT_COLUMNS.forEach((column) => {
    headingRow.append(sortableHeading(column, userColumnSort, (key) => {
      userColumnSort = accountLogic.nextColumnSort(userColumnSort, key);
      renderCapacity();
      screenReaderStatus.textContent = columnSortAnnouncement("User to account mapping", USER_SORT_COLUMNS, userColumnSort);
    }));
  });
  head.append(headingRow);

  const body = node("tbody");
  rows.forEach(({ account, user, assigned }) => {
    const row = node("tr");
    if (user.stale) {
      row.classList.add("is-stale");
    }

    const usernameCell = node("th", "mapping-username", user.username || "unknown");
    usernameCell.scope = "row";
    row.append(usernameCell);

    const email = assigned ? accountLabel(account) : "Unassigned";
    const accountCell = node("td", assigned ? "mapping-account" : "mapping-account unavailable-value", email);
    accountCell.title = email;
    row.append(accountCell);

    row.append(node("td", "mapping-role", titleCase(user.role || "consumer")));

    const version = accountLogic.codexVersion(user);
    const versionCell = node("td", version === "—" ? "mapping-version unavailable-value" : "mapping-version", version);
    versionCell.dataset.versionUser = user.username || "";
    const versionObservedAt = user && user.codexVersionObservedAt ? user.codexVersionObservedAt : "";
    versionCell.title = version === "—"
      ? "No per-user Codex CLI version has been observed"
      : `Last observed Codex CLI for this user: ${version} — ${formatClock(versionObservedAt, false)} (${relativeTime(versionObservedAt)})`;
    versionCell.setAttribute("aria-label", versionCell.title);
    row.append(versionCell);

    const chatsCell = node("td", "mapping-chats");
    const chatStatus = accountLogic.userChatStatus(assigned ? account : null, user);
    if (chatStatus.kind === "active") {
      appendDisclosure(
        chatsCell,
        accountLogic.chatStateSummary(chatStatus.chats),
        chatStatus.chats.map((chat) => chatDetail(account, chat)),
        "chat-list-item",
        accountLogic.userChatDisclosureKey(account, user),
      );
    } else if (chatStatus.kind === "unknown") {
      const unknown = node("span", "chat-coverage unknown", "Unknown");
      unknown.title = "This user's collector did not report active-chat coverage";
      chatsCell.append(unknown);
    } else if (chatStatus.kind === "empty") {
      chatsCell.append(node("span", "chat-coverage", accountLogic.chatStateSummary([])));
    } else {
      const unavailable = node("span", "unavailable-value", "—");
      unavailable.title = user && user.role === "anchor"
        ? "Anchor users do not report active chats"
        : "Active chats are unavailable without an assigned account";
      chatsCell.append(unavailable);
    }
    row.append(chatsCell);

    const presentation = userStatusPresentation(user);
    const stateCell = node("td", "mapping-state");
    stateCell.append(node("span", `status-pill ${presentation.className}`.trim(), presentation.label));
    row.append(stateCell);

    const observedValue = accountLogic.observedTimestamp(user.lastSeenAt, user.lastGoodAt);
    const observedCell = node("td", "mapping-observed", relativeTime(observedValue));
    observedCell.dataset.userObserved = user.username || "";
    observedCell.dataset.relativeTime = observedValue === null ? "" : new Date(observedValue).toISOString();
    row.append(observedCell);
    labelTableRow(row, USER_SORT_COLUMNS);
    body.append(row);
  });

  if (rows.length === 0) {
    const emptyRow = node("tr", "empty-row");
    const emptyCell = node("td", "empty-cell", localunitarityOnly
      ? "No users mapped to matching localunitarity Gmail accounts"
      : "No users available");
    emptyCell.colSpan = 7;
    emptyRow.append(emptyCell);
    body.append(emptyRow);
  }

  table.append(caption, head, body);
  userMappingRoot.replaceChildren(table);
  userMappingRoot.setAttribute("aria-busy", "false");
  userMappingCount.textContent = `${rows.length} user${rows.length === 1 ? "" : "s"}`;
  restoreTableFocus(userMappingRoot, focusedDisclosureKey, focusedHeaderKey);
}

function localDayStart(value) {
  const date = new Date(value);
  return new Date(date.getFullYear(), date.getMonth(), date.getDate());
}

function resetWindowsFor(account) {
  const normalized = normalizedHistoryByAccount.get(account.accountKey);
  const windows = normalized ? normalized.windows.slice() : [];
  const active = anchoredReset(account);
  if (active && active.resetsAt && active.windowStartedAt) {
    const duplicate = windows.some((event) => Number(event.resetsAt) === Number(active.resetsAt));
    if (!duplicate) {
      windows.push({ ...active, kind: "active" });
    }
  }
  return windows;
}

function timelineGeometry(accounts) {
  const now = Date.now();
  const retentionDays = accountLogic.historyRetentionDays(
    historyStatus && historyStatus.retentionDays,
    DEFAULT_HISTORY_DAYS,
  );
  const oldestAllowed = now - retentionDays * DAY_MS;
  let earliest = now - DAY_MS;
  accounts.forEach((account) => {
    resetWindowsFor(account).forEach((windowValue) => {
      const started = Number(windowValue.windowStartedAt) * 1000;
      if (Number.isFinite(started)) {
        earliest = Math.min(earliest, Math.max(oldestAllowed, started));
      }
    });
    adjustmentsFor(account.accountKey).forEach((adjustment) => {
      const detected = validDate(adjustment.detectedAt);
      if (detected) {
        earliest = Math.min(earliest, Math.max(oldestAllowed, detected.getTime()));
      }
    });
    resetPointsFor(account.accountKey).forEach((point) => {
      const at = Number(point.at) * 1000;
      if (Number.isFinite(at)) {
        earliest = Math.min(earliest, Math.max(oldestAllowed, at));
      }
    });
  });
  const start = localDayStart(earliest).getTime();
  const end = now + 7 * DAY_MS;
  const labelWidth = window.matchMedia("(max-width: 620px)").matches ? 112 : 164;
  const available = Math.max(320, timelineRoot.clientWidth - labelWidth);
  const dayWidth = Math.max(96, Math.min(156, available / 7));
  const pixelsPerMs = dayWidth / DAY_MS;
  const width = labelWidth + Math.ceil((end - start) * pixelsPerMs);
  return { start, end, labelWidth, dayWidth, pixelsPerMs, width };
}

function renderTimelineAdjustment(lane, adjustment, geometry, account) {
  const detected = validDate(adjustment && adjustment.detectedAt);
  if (!detected || detected.getTime() < geometry.start || detected.getTime() > geometry.end) {
    return;
  }
  const marker = node("button", "adjustment-marker");
  marker.type = "button";
  marker.style.left = `${timelineLeft(detected.getTime(), geometry)}px`;
  marker.dataset.adjustmentId = adjustmentID(account.accountKey, adjustment);
  marker.dataset.timelineMarkerId = `adjustment:${marker.dataset.adjustmentId}`;
  const detail = `${accountLabel(account)}: ${adjustmentDescription(adjustment, true)}`;
  configureTimelineDetailMarker(
    marker,
    detail,
    `${accountLabel(account)}. ${adjustmentDescription(adjustment)}`,
  );
  const diamond = node("span", "adjustment-diamond");
  diamond.setAttribute("aria-hidden", "true");
  marker.append(diamond);
  lane.append(marker);
}

function timelineLeft(timestamp, geometry) {
  return geometry.labelWidth + (timestamp - geometry.start) * geometry.pixelsPerMs;
}

function renderTimelineWindow(lane, windowValue, geometry, account, resetPoints) {
  const start = Number(windowValue.windowStartedAt) * 1000;
  const end = Number(windowValue.resetsAt) * 1000;
  if (!Number.isFinite(start) || !Number.isFinite(end) || end < geometry.start || start > geometry.end) {
    return;
  }
  const clippedStart = Math.max(start, geometry.start);
  const clippedEnd = Math.min(end, geometry.end);
  const track = node("span", `reset-window ${windowValue.kind === "active" ? "active" : "history"}`);
  if (account.stale && windowValue.kind === "active") {
    track.classList.add("stale");
  }
  track.style.left = `${timelineLeft(clippedStart, geometry)}px`;
  track.style.width = `${Math.max(2, (clippedEnd - clippedStart) * geometry.pixelsPerMs)}px`;
  lane.append(track);

  const representedByResetPoint = windowValue.kind === "history" &&
    accountLogic.resetPointMatchesWindow(resetPoints, windowValue.resetsAt);
  if (!representedByResetPoint && end >= geometry.start && end <= geometry.end) {
    const marker = node("span", `reset-marker ${windowValue.kind === "active" ? "next" : "past"}`);
    marker.style.left = `${timelineLeft(end, geometry)}px`;
    marker.title = `${windowValue.kind === "active" ? "Next reset" : "Completed reset"}: ${formatDateTime(new Date(end))}`;
    marker.setAttribute("aria-hidden", "true");
    lane.append(marker);
  }
}

function resetPointDescription(point) {
  const resetAt = validDate(point && point.at, true);
  if (!resetAt) {
    return "Reset time unavailable";
  }
  const used = Number(point.usedPercentBefore);
  if (point.kind === "inferred_early") {
    const detectedAt = validDate(point.detectedAt);
    const priorAt = validDate(point.previousScheduledAt, true);
    const nextAt = validDate(point.nextScheduledAt, true);
    const details = [
      `Inferred early reset at ${formatDateTime(resetAt)}`,
      `${used}% used immediately before the observed drop`,
      "inferred from usage falling before the prior schedule; not provider-confirmed",
    ];
    if (priorAt) {
      details.push(`previously scheduled for ${formatDateTime(priorAt)}`);
    }
    if (nextAt) {
      details.push(`next schedule moved to ${formatDateTime(nextAt)}`);
    }
    if (detectedAt) {
      details.push(`detected ${formatDateTime(detectedAt)}`);
    }
    return details.join("; ");
  }
  return `Scheduled reset at ${formatDateTime(resetAt)}; ${used}% used immediately before reset`;
}

function renderTimelineResetPoint(lane, point, geometry, account, sourceAdjustment) {
  const at = Number(point && point.at) * 1000;
  if (!Number.isFinite(at) || at < geometry.start || at > geometry.end) {
    return;
  }
  const inferred = point.kind === "inferred_early";
  const marker = node("button", `reset-point ${inferred ? "inferred-early" : "scheduled"}`);
  marker.type = "button";
  marker.dataset.timelineMarkerId = ["reset", account.accountKey, point.kind, point.at, point.detectedAt].join(":");
  const description = resetPointDescription(point);
  marker.style.left = `${timelineLeft(at, geometry)}px`;
  marker.title = description;
  const shape = node("span", "reset-point-shape");
  shape.setAttribute("aria-hidden", "true");
  marker.append(shape);
  let detail = `${accountLabel(account)}: ${description}`;
  let ariaLabel = `${accountLabel(account)}. ${description}.`;
  if (sourceAdjustment) {
    marker.classList.add("with-adjustment");
    marker.dataset.adjustmentId = adjustmentID(account.accountKey, sourceAdjustment);
    const badge = node("span", "reset-point-adjustment-badge");
    badge.setAttribute("aria-hidden", "true");
    marker.append(badge);
    detail += ` · Server adjustment: ${adjustmentDescription(sourceAdjustment, true)}`;
    ariaLabel += ` Related server adjustment. ${adjustmentDescription(sourceAdjustment)}`;
  }
  configureTimelineDetailMarker(marker, detail, ariaLabel);
  lane.append(marker);
}

function setTimelineToNow(smooth = false) {
  if (!timelineRange) {
    return;
  }
  const target = Math.max(0, timelineLeft(Date.now(), timelineRange) - timelineRange.labelWidth - 16);
  timelineRoot.scrollTo({ left: target, behavior: scrollBehavior(smooth) });
}

function scrollBehavior(smooth) {
  return smooth && !window.matchMedia("(prefers-reduced-motion: reduce)").matches
    ? "smooth"
    : "auto";
}

function renderTimeline(accounts) {
  let anchorTimestamp = null;
  const focusedTimelineMarkerID = document.activeElement && document.activeElement.dataset
    ? document.activeElement.dataset.timelineMarkerId || null
    : null;
  if (timelineInitialized && timelineRange) {
    anchorTimestamp = timelineRange.start
      + Math.max(0, timelineRoot.scrollLeft) / timelineRange.pixelsPerMs;
  }

  const geometry = timelineGeometry(accounts);
  resetTimelineDetail();
  const canvas = node("div", "timeline-canvas");
  canvas.style.width = `${geometry.width}px`;
  canvas.style.setProperty("--label-width", `${geometry.labelWidth}px`);
  canvas.style.setProperty("--day-width", `${geometry.dayWidth}px`);

  const axis = node("div", "timeline-axis");
  axis.style.width = `${geometry.width}px`;
  let day = localDayStart(geometry.start);
  while (day.getTime() <= geometry.end) {
    const tick = node("div", "day-tick", formatDay(day));
    tick.style.left = `${timelineLeft(day.getTime(), geometry)}px`;
    axis.append(tick);
    day = new Date(day.getFullYear(), day.getMonth(), day.getDate() + 1);
  }
  const corner = node("div", "timeline-corner", "OpenAI account");
  corner.setAttribute("aria-hidden", "true");
  axis.append(corner);
  canvas.append(axis);

  accounts.forEach((account) => {
    const lane = node("div", "timeline-lane");
    lane.style.width = `${geometry.width}px`;
    const label = node("div", "lane-label");
    const labelText = accountLabel(account);
    label.append(node("strong", "", labelText));
    const active = anchoredReset(account);
    const usage = canonicalMainUsage(account);
    let summary = "No weekly data";
    if (active && active.resetsAt) {
      summary = countdown(active.resetsAt);
    } else if (usage && isFloatingUnusedWindow(account, usage)) {
      summary = "Starts on next use";
    }
    const laneSummary = node("span", "", summary);
    if (active && active.resetsAt) laneSummary.dataset.countdown = String(active.resetsAt);
    label.append(laneSummary);
    lane.append(label);

    const windows = resetWindowsFor(account);
    const resetPoints = resetPointsFor(account.accountKey);
    windows.forEach((windowValue) => renderTimelineWindow(lane, windowValue, geometry, account, resetPoints));
    const adjustments = adjustmentsFor(account.accountKey);
    const representedAdjustments = new Set();
    resetPoints.forEach((point) => {
      const adjustmentIndex = adjustments.findIndex((adjustment, index) =>
        !representedAdjustments.has(index) && accountLogic.resetPointMatchesAdjustment(point, adjustment));
      const sourceAdjustment = adjustmentIndex >= 0 ? adjustments[adjustmentIndex] : null;
      if (sourceAdjustment) {
        representedAdjustments.add(adjustmentIndex);
      }
      renderTimelineResetPoint(lane, point, geometry, account, sourceAdjustment);
    });
    adjustments.forEach((adjustment, index) => {
      if (!representedAdjustments.has(index)) {
        renderTimelineAdjustment(lane, adjustment, geometry, account);
      }
    });

    if (windows.length === 0 && resetPoints.length === 0) {
      const empty = node("span", "lane-empty", usage ? "No fixed reset" : "No weekly data");
      empty.style.left = `${timelineLeft(Date.now(), geometry) + 22}px`;
      lane.append(empty);
    }

    const accessible = node("span", "visually-hidden");
    const completed = windows.filter((windowValue) => windowValue.kind === "history");
    const currentSummary = active && active.resetsAt
      ? `${labelText} next resets ${formatClock(active.resetsAt)}.`
      : `${labelText} has no fixed weekly reset.`;
    const scheduledPoints = resetPoints.filter((point) => point.kind === "scheduled");
    const inferredPoints = resetPoints.filter((point) => point.kind === "inferred_early");
    let historySummary;
    if (resetPoints.length > 0) {
      const mostRecent = resetPoints[resetPoints.length - 1];
      historySummary = ` ${resetPoints.length} reset point${resetPoints.length === 1 ? "" : "s"} tracked: ` +
        `${scheduledPoints.length} scheduled and ${inferredPoints.length} inferred early; most recent ${formatClock(mostRecent.at)}.`;
      if (inferredPoints.length > 0) {
        historySummary += " Early reset points are inferred from a usage drop before the prior schedule, not provider-confirmed.";
      }
    } else {
      historySummary = completed.length > 0
        ? ` ${completed.length} completed reset${completed.length === 1 ? "" : "s"} tracked; most recent ${formatClock(completed[completed.length - 1].resetsAt)}.`
        : " No completed resets tracked yet.";
    }
    const recentAdjustmentAt = adjustments.length > 0
      ? validDate(adjustments[adjustments.length - 1].detectedAt)
      : null;
    const adjustmentSummary = adjustments.length > 0
      ? ` ${adjustments.length} server adjustment${adjustments.length === 1 ? "" : "s"} tracked; most recent detected ${recentAdjustmentAt ? formatDateTime(recentAdjustmentAt) : "at an unknown time"}.`
      : " No server adjustments tracked yet.";
    accessible.textContent = currentSummary + historySummary + adjustmentSummary;
    lane.append(accessible);
    canvas.append(lane);
  });

  if (accounts.length === 0) {
    canvas.classList.add("is-empty");
    canvas.append(node("div", "timeline-empty", localunitarityOnly
      ? "No matching localunitarity Gmail accounts"
      : "No accounts available"));
  }

  const nowLine = node("span", "now-line");
  nowLine.style.left = `${timelineLeft(Date.now(), geometry)}px`;
  nowLine.dataset.nowLine = "true";
  nowLine.append(node("span", "", "Now"));
  canvas.append(nowLine);

  timelineRoot.replaceChildren(canvas);
  timelineRoot.setAttribute("aria-busy", "false");
  timelineRange = geometry;

  if (!timelineInitialized) {
    timelineInitialized = true;
    requestAnimationFrame(() => setTimelineToNow(false));
  } else if (anchorTimestamp !== null) {
    const restored = Math.max(0, (anchorTimestamp - geometry.start) * geometry.pixelsPerMs);
    timelineRoot.scrollLeft = restored;
  }

  if (focusedTimelineMarkerID) {
    const marker = Array.from(timelineRoot.querySelectorAll("[data-timeline-marker-id]"))
      .find((candidate) => candidate.dataset.timelineMarkerId === focusedTimelineMarkerID);
    if (marker) {
      marker.focus({ preventScroll: true });
    }
  }

  if (historyStatus && historyStatus.degraded) {
    trackingCopy.textContent = "Live usage is available, but reset history could not be saved. The service will retry automatically.";
    trackingCopy.classList.add("warning-copy");
  } else if (historyStatus && historyStatus.trackingSince) {
    trackingCopy.classList.remove("warning-copy");
    const since = validDate(historyStatus.trackingSince);
    const adjustmentsSince = validDate(historyStatus.adjustmentsTrackingSince);
    const inferredCount = accounts.reduce((total, account) => total +
      resetPointsFor(account.accountKey).filter((point) => point.kind === "inferred_early").length, 0);
    const inferenceCopy = inferredCount > 0
      ? ` ${inferredCount} early reset${inferredCount === 1 ? " is" : "s are"} inferred from usage dropping before schedule, not provider-confirmed.`
      : "";
    trackingCopy.textContent = since
      ? `Reset history since ${formatDateTime(since)}; server adjustments since ${formatDateTime(adjustmentsSince || since)}. Retained for ${accountLogic.historyRetentionDays(historyStatus.retentionDays, DEFAULT_HISTORY_DAYS)} days.${inferenceCopy}`
      : "Scroll left to review completed weekly windows and server adjustments.";
  } else {
    trackingCopy.classList.remove("warning-copy");
    trackingCopy.textContent = "Reset history begins when the first weekly window becomes anchored.";
  }
}

function render() {
  capacityScheduler.request();
}

function sectionOpen(section) {
  return !section || section.open;
}

function updateCapacityFreshness() {
  const accounts = new Map(currentStatus.accounts.map((account) => [account.accountKey, account]));
  const users = new Map((currentStatus.unassignedUsers || []).map((user) => [user.username, user]));
  currentStatus.accounts.forEach((account) => (account.users || []).forEach((user) => users.set(user.username, user)));
  [accountsRoot, accountInspector].forEach((root) => root.querySelectorAll("[data-account-observed]").forEach((element) => {
    const account = accounts.get(element.dataset.accountObserved);
    const observed = accountLogic.observedTimestamp(account && account.observedAt, account && account.lastSeenAt);
    setData(element, "relativeTime", observed === null ? "" : new Date(observed).toISOString());
  }));
  if (sectionOpen(userMappingSection)) {
    userMappingRoot.querySelectorAll("[data-user-observed]").forEach((element) => {
      const user = users.get(element.dataset.userObserved);
      const observed = accountLogic.observedTimestamp(user && user.lastSeenAt, user && user.lastGoodAt);
      setData(element, "relativeTime", observed === null ? "" : new Date(observed).toISOString());
    });
    userMappingRoot.querySelectorAll("[data-version-user]").forEach((element) => {
      const user = users.get(element.dataset.versionUser);
      const version = accountLogic.codexVersion(user);
      const observed = user && user.codexVersionObservedAt || "";
      const title = version === "—" ? "No per-user Codex CLI version has been observed"
        : `Last observed Codex CLI for this user: ${version} — ${formatClock(observed, false)} (${relativeTime(observed)})`;
      if (element.title !== title) {
        element.title = title;
        element.setAttribute("aria-label", title);
      }
    });
  }
  [accountsRoot, accountInspector, ...(sectionOpen(userMappingSection) ? [userMappingRoot] : [])].forEach((root) => {
    root.querySelectorAll("[data-chat-account]").forEach((element) => {
      const account = accounts.get(element.dataset.chatAccount);
      const chat = accountLogic.accountChats(account)[Number(element.dataset.chatIndex)];
      const time = element.querySelector("[data-relative-time]");
      if (time && chat) setData(time, "relativeTime", chat.updatedAt || "");
    });
  });
}

function renderCapacity() {
  if (!currentStatus || !Array.isArray(currentStatus.accounts)) {
    return;
  }
  const inspectorFocus = accountInspectorFocus() || responsiveInspectorFocus;
  const accounts = displayedAccounts();
  updateViewControls(accounts.length);
  const activeResets = {};
  const floatingWindows = {};
  accounts.forEach((account) => {
    activeResets[account.accountKey] = anchoredReset(account);
    floatingWindows[account.accountKey] = isFloatingUnusedWindow(account, canonicalMainUsage(account));
  });
  const options = { activeResets, floatingWindows, localOnly: localunitarityOnly };
  const accountSignature = renderLogic.accountTableSignature(accounts, {
    ...options, sort: accountColumnSort, observedSort: accountColumnSort.some((column) => column.key === "observed"),
  });
  if (accountSignature !== lastAccountSignature) {
    renderAccountSummary(accounts);
    lastAccountSignature = accountSignature;
  }
  const inspectorSignature = JSON.stringify([selectedAccountKey, accountSignature,
    renderLogic.userMappingSignature(currentStatus.accounts, [], {})]);
  if (inspectorSignature !== lastInspectorSignature) {
    renderAccountInspector(accounts);
    lastInspectorSignature = inspectorSignature;
  }
  mountAccountInspector();
  restoreAccountInspectorFocus(inspectorFocus);
  const mappingSignature = renderLogic.userMappingSignature(accounts, currentStatus.unassignedUsers, {
    ...options, sort: userColumnSort, hideDummyUsers, observedSort: userColumnSort.some((column) => column.key === "observed"),
  });
  if (sectionOpen(userMappingSection) && mappingSignature !== lastMappingSignature) {
    renderUserMapping(accounts);
    lastMappingSignature = mappingSignature;
  } else if (!sectionOpen(userMappingSection)) {
    const count = accountLogic.userAccountRows(accounts, currentStatus.unassignedUsers, !localunitarityOnly)
      .filter((row) => !hideDummyUsers || !accountLogic.isDummyUsername(row.user.username)).length;
    setText(userMappingCount, `${count} user${count === 1 ? "" : "s"}`);
  }
  if (sectionOpen(timelineSection)) {
    const timelineSignature = renderLogic.timelineSignature(accounts, {
      ...options, historyVersion, width: timelineRoot.clientWidth,
      smallViewport: window.matchMedia("(max-width: 620px)").matches, day: localDayStart(Date.now()).getTime(),
    });
    if (timelineSignature !== lastTimelineSignature) {
      renderTimeline(accounts);
      lastTimelineSignature = timelineSignature;
    }
  }
  demoBanner.hidden = activeDashboardTab === "storage" || !currentStatus.demo;
  setText(updatedAt, relativeTime(currentStatus.generatedAt));
  const generated = validDate(currentStatus.generatedAt);
  if (generated) {
    updatedAt.dateTime = generated.toISOString();
    updatedAt.title = formatDateTime(generated);
  }
  updateCapacityFreshness();
  updateClockText();
  announceStatusChanges(currentStatus);
}

function updateClockText() {
  if (document.hidden) return;
  const roots = activeDashboardTab === "storage" ? [storagePanel] : [accountsRoot, accountInspector,
    ...(sectionOpen(userMappingSection) ? [userMappingRoot] : []), ...(sectionOpen(timelineSection) ? [timelineRoot] : [])];
  roots.forEach((root) => {
    root.querySelectorAll("[data-countdown]").forEach((element) => setText(element, countdown(element.dataset.countdown)));
    root.querySelectorAll("[data-compact-countdown]").forEach((element) => setText(element, compactCountdown(element.dataset.compactCountdown)));
    root.querySelectorAll("[data-relative-time]").forEach((element) => setText(element, relativeTime(element.dataset.relativeTime)));
    root.querySelectorAll("[data-index-elapsed-start]").forEach((element) => {
      const started = Date.parse(element.dataset.indexElapsedStart);
      setText(element, storageLogic.formatElapsed(Math.max(0, Math.floor((Date.now() - started) / 1000))));
    });
  });
  if (activeDashboardTab === "storage") updateCleanupControls();
  if (currentStatus && activeDashboardTab === "capacity") {
    setText(updatedAt, relativeTime(currentStatus.generatedAt));
  }
  if (timelineRange && activeDashboardTab === "capacity" && sectionOpen(timelineSection)) {
    const line = timelineRoot.querySelector("[data-now-line]");
    if (line) {
      line.style.left = `${timelineLeft(Date.now(), timelineRange)}px`;
    }
  }
}

function acceptStatus(status) {
  if (!status || status.schemaVersion !== 2 || !Array.isArray(status.accounts)) {
    return;
  }
  const incomingGenerated = validDate(status.generatedAt);
  const currentGenerated = currentStatus ? validDate(currentStatus.generatedAt) : null;
  if (incomingGenerated && currentGenerated && incomingGenerated < currentGenerated) {
    return;
  }
  const revision = Number(status.revision);
  const newerEpoch = incomingGenerated && currentGenerated && incomingGenerated > currentGenerated;
  const restarted = Number.isFinite(revision) && revision < latestStatusRevision && newerEpoch;
  if (Number.isFinite(revision) && revision < latestStatusRevision && !restarted) {
    return;
  }
  latestStatusRevision = Number.isFinite(revision) ? revision : latestStatusRevision;
  currentStatus = status;
  render();
}

function announceStatusChanges(status) {
  const announcementSignature = JSON.stringify(status.accounts.map((account) => {
    const usage = canonicalMainUsage(account);
    return [
      account.accountKey,
      accountEmail(account),
      account.state,
      Boolean(account.stale),
      usage ? usage.usedPercent : null,
      usage ? usage.resetsAt : null,
      resetCreditsAvailable(account),
      account.usageCredits ? [account.usageCredits.hasCredits, account.usageCredits.unlimited, account.usageCredits.balance] : null,
      account.lifetimeTokens,
      account.anchorHealth,
      Array.isArray(account.users) ? account.users.map((user) => [
        user.username,
        user.state,
        user.stale,
        user.codexVersion,
        user.activeChatsKnown,
      ]) : [],
      accountLogic.accountChats(account).map((chat) => [chat.taskName, chat.username, chat.startedAt]),
    ];
  }));
  if (announcementSignature !== lastAnnouncementSignature) {
    screenReaderStatus.textContent = lastAnnouncementSignature
      ? "Account usage, credits, or reset state updated."
      : `Usage loaded. ${selectionCount.textContent}.`;
    lastAnnouncementSignature = announcementSignature;
  }
}

function acceptHistory(history) {
  if (!history || history.schemaVersion !== HISTORY_SCHEMA_VERSION || !Array.isArray(history.accounts)) {
    return;
  }
  const incomingGenerated = validDate(history.generatedAt);
  const currentGenerated = historyStatus ? validDate(historyStatus.generatedAt) : null;
  if (incomingGenerated && currentGenerated && incomingGenerated < currentGenerated) {
    return;
  }
  const revision = Number(history.revision);
  const newerEpoch = incomingGenerated && currentGenerated && incomingGenerated > currentGenerated;
  const restarted = Number.isFinite(revision) && revision < latestHistoryRevision && newerEpoch;
  if (Number.isFinite(revision) && revision < latestHistoryRevision && !restarted) {
    return;
  }
  const unchangedRevision = historyStatus && Number.isFinite(revision) && revision === latestHistoryRevision &&
    history.trackingSince === historyStatus.trackingSince &&
    history.adjustmentsTrackingSince === historyStatus.adjustmentsTrackingSince &&
    history.retentionDays === historyStatus.retentionDays && Boolean(history.degraded) === Boolean(historyStatus.degraded);
  latestHistoryRevision = Number.isFinite(revision) ? revision : latestHistoryRevision;
  if (unchangedRevision) {
    historyStatus = history;
    return;
  }
  const signature = renderLogic.historySignature(history);
  if (signature === lastHistorySignature) {
    historyStatus = history;
    return;
  }
  lastHistorySignature = signature;
  historyVersion += 1;
  historyByAccount.clear();
  normalizedHistoryByAccount.clear();
  history.accounts.forEach((account) => {
    historyByAccount.set(account.accountKey, account);
    normalizedHistoryByAccount.set(account.accountKey, {
      windows: (account.events || []).filter((event) => event && event.resetsAt && event.windowStartedAt)
        .map((event) => ({ ...event, kind: "history" })),
      resetPoints: accountLogic.accountResetPoints(account),
    });
  });
  const incomingAdjustmentIDs = new Set();
  history.accounts.forEach((account) => {
    if (Array.isArray(account.adjustments)) {
      account.adjustments.forEach((adjustment) => {
        incomingAdjustmentIDs.add(adjustmentID(account.accountKey, adjustment));
      });
    }
  });
  if (knownAdjustmentIDs !== null) {
    let added = 0;
    incomingAdjustmentIDs.forEach((id) => {
      if (!knownAdjustmentIDs.has(id)) {
        added++;
      }
    });
    if (added > 0 && !document.hidden && activeDashboardTab === "capacity") {
      screenReaderStatus.textContent = `${added} new server adjustment${added === 1 ? "" : "s"} recorded.`;
    }
  }
  knownAdjustmentIDs = incomingAdjustmentIDs;
  historyStatus = history;
  if (currentStatus) {
    render();
  }
}

async function fetchStatus() {
  if (document.hidden || activeDashboardTab !== "capacity" || statusRequestPending) return;
  statusRequestPending = true;
  try {
    const response = await fetch("/api/v1/status", {
      cache: "no-store",
      headers: { Accept: "application/json" },
    });
    if (!response.ok) {
      throw new Error("status request failed");
    }
    acceptStatus(await response.json());
    if (!streamHasOpened) {
      setConnection("", "Snapshot loaded");
    }
  } catch {
    if (!currentStatus) {
      setConnection("offline", "Unavailable");
    }
  } finally {
    statusRequestPending = false;
  }
}

async function fetchHistory() {
  if (document.hidden || activeDashboardTab !== "capacity" || historyRequestPending) return;
  historyRequestPending = true;
  try {
    const response = await fetch("/api/v1/history", {
      cache: "no-store",
      headers: { Accept: "application/json" },
    });
    if (!response.ok) {
      return;
    }
    acceptHistory(await response.json());
  } catch {
    // Current usage remains useful while retained history is unavailable.
  } finally {
    historyRequestPending = false;
  }
}

function connectEvents() {
  const stream = new EventSource("/api/v1/events");
  stream.addEventListener("open", () => {
    // Revisions are process-local for live state. A reconnect may follow a
    // service restart, so allow the new process to begin again at revision 0.
    latestStatusRevision = -1;
    latestHistoryRevision = -1;
    streamHasOpened = true;
    setConnection("live", "Live updates");
    fetchHistory();
  });
  stream.addEventListener("snapshot", (event) => {
    try {
      acceptStatus(JSON.parse(event.data));
    } catch {
      setConnection("offline", "Invalid update");
    }
  });
  stream.addEventListener("error", () => {
    streamHasOpened = false;
    setConnection("offline", "Reconnecting");
  });
}

function storageKey(username, root, path = "", view = "") {
  return JSON.stringify(view ? [view, username, root, path] : [username, root, path]);
}

function storageDisclosures() {
  return [storageUsersRoot, storageCommonRoot, storageSharedRoot]
    .flatMap((root) => [...root.querySelectorAll("details[data-storage-key]")]);
}

function sharedDirectoryFocusTarget() {
  return storageSharedRoot.querySelector("button[data-shared-directory-toggle]") || storageSharedRoot.querySelector("summary");
}

function storageDisclosureFocusTarget(key, wasShared) {
  const disclosure = storageDisclosures().find((details) => details.dataset.storageKey === key);
  return disclosure ? disclosure.querySelector("summary") : wasShared ? sharedDirectoryFocusTarget() : null;
}

function storageDisclosure(key, className, open = false) {
  const details = node("details", className);
  details.dataset.storageKey = key;
  details.open = storageDisclosureState.has(key) ? storageDisclosureState.get(key) : open;
  details.addEventListener("toggle", () => {
    if (storageUsersRoot.contains(details) || storageCommonRoot.contains(details) || storageSharedRoot.contains(details)) {
      storageDisclosureState.set(key, details.open);
    }
  });
  return details;
}

function storageAmount(value, partial = false) {
  const amount = storageLogic.bytes(value);
  const text = `${partial && amount !== null ? "≥ " : ""}${storageLogic.formatBytes(amount)}`;
  const element = node("span", "storage-amount", text);
  if (amount === null) {
    element.classList.add("unavailable-value");
  } else {
    element.title = `${partial ? "At least " : ""}${integerFormatter.format(amount)} bytes`;
  }
  return element;
}

function storageMetric(label, value, partial = false) {
  const metric = node("span", "storage-metric");
  metric.append(node("span", "storage-metric-label", label), storageAmount(value, partial));
  return metric;
}

function storageTextMetric(label, text) {
  const metric = node("span", "storage-metric");
  const amount = node("span", "storage-amount", text);
  if (text === "Unknown") amount.classList.add("unavailable-value");
  metric.append(node("span", "storage-metric-label", label), amount);
  return metric;
}

function storageObserved(observedAt, missingText) {
  const observed = validDate(observedAt);
  if (!observed || observed.getUTCFullYear() <= 1) return node("span", "storage-observed", missingText);
  const time = timeNode("storage-observed", observed, relativeTime(observed.toISOString()));
  time.dataset.relativeTime = observed.toISOString();
  return time;
}

function renderStorageProgressHint(root, showBar = false) {
  const progress = storageLogic.indexProgress(root);
  if (!progress) return null;
  const hint = node("span", `storage-index-hint${progress.active ? " active" : ""}`);
  hint.append(node("span", "storage-index-hint-label",
    `${titleCase(root.label)} · ${progress.label}${progress.elapsedSeconds !== null ? ` · ${storageLogic.formatElapsed(progress.elapsedSeconds)}` : ""}`));
  if (showBar && progress.active) {
    const bar = node("span", "storage-index-progress-bar");
    bar.setAttribute("role", "progressbar");
    bar.setAttribute("aria-label", `${root.path || root.label}: ${progress.label}. Total work is unknown.`);
    bar.setAttribute("aria-valuetext", "In progress; total work and percentage are unknown");
    bar.append(node("span", "storage-index-progress-fill"));
    hint.append(bar);
  }
  return hint;
}

function renderStorageIndexProgress(root) {
  const progress = storageLogic.indexProgress(root);
  if (!progress) return null;
  const wrapper = node("section", `storage-index-progress${progress.active ? " active" : ""}${progress.state === "failed" || progress.state === "interrupted" ? " warning" : ""}`);
  wrapper.dataset.indexState = progress.state;
  const heading = node("div", "storage-index-progress-heading");
  const title = node("span", "storage-index-progress-title", progress.label);
  title.setAttribute("role", "status");
  heading.append(title, storageObserved(progress.updatedAt, "Heartbeat unavailable"));
  wrapper.append(heading);
  if (progress.active) {
    const bar = node("div", "storage-index-progress-bar");
    bar.setAttribute("role", "progressbar");
    bar.setAttribute("aria-label", `${root.path || root.label}: ${progress.label}. Total work is unknown.`);
    bar.setAttribute("aria-valuetext", "In progress; total work and percentage are unknown");
    bar.append(node("span", "storage-index-progress-fill"));
    wrapper.append(bar);
  }
  const metrics = node("div", "storage-index-progress-metrics");
  if (progress.elapsedSeconds !== null) {
    const elapsed = storageTextMetric(progress.active ? "Elapsed" : "Last active for", storageLogic.formatElapsed(progress.elapsedSeconds));
    if (progress.active && progress.startedAt) elapsed.querySelector(".storage-amount").dataset.indexElapsedStart = progress.startedAt;
    metrics.append(elapsed);
  }
  for (const [label, value] of [["Files processed", progress.files], ["Directories visited", progress.directories]]) {
    if (value !== null) metrics.append(storageTextMetric(label, integerFormatter.format(value)));
  }
  if (progress.allocatedBytes !== null) metrics.append(storageMetric("Allocated counted", progress.allocatedBytes));
  if (metrics.childElementCount) wrapper.append(metrics);
  const copy = progress.state === "waiting"
    ? "Not currently scanning. The next background retry starts when the shared indexing slot is free."
    : progress.state === "failed"
      ? "The attempt did not finish. Any previous completed index remains below; background retries continue."
      : progress.state === "interrupted"
        ? "No recent heartbeat: running status is unknown. Any previous completed index remains below."
        : "Total work is unknown, so no percentage or ETA is available. Counters can arrive in bursts; a quiet counter does not mean indexing has stopped.";
  wrapper.append(node("p", "storage-index-progress-copy", copy));
  return wrapper;
}

function renderFilesystemQuota(user, label) {
  const root = storageLogic.quotaRoot(user, label);
  const shared = label === "shared";
  const wrapper = node("section", "storage-quota-root");
  wrapper.append(node("h4", "storage-quota-label", shared ? "Shared · user-owned space" : "Home · ZFS dataset"));
  wrapper.append(node("code", "storage-root-path", shared ? `/shared · owned by ${user.username}`
    : root && root.path || `/home/${user.username}`));
  const metrics = node("div", "storage-quota-metrics");
  metrics.append(storageMetric(shared ? "User-owned used" : "ZFS used", storageLogic.quotaMeasurement(root, "usedBytes")),
    storageTextMetric(shared ? "User quota" : "Home quota", storageLogic.quotaLimitText(root)),
    storageMetric(storageLogic.quotaUnlimited(root) ? "Filesystem free" : "Available", storageLogic.quotaFree(root)));
  wrapper.append(metrics);
  if (root && root.state === "ok") {
    const quota = storageLogic.quotaMeasurement(root, "quotaBytes");
    if (quota !== null) wrapper.append(storageBar(storageLogic.quotaMeasurement(root, "usedBytes"), quota));
    const scope = shared
      ? "Counts files owned by this Linux user anywhere in /shared. Directory location and file ownership are independent."
      : "Authoritative filesystem accounting, independent of the directory scan below.";
    wrapper.append(node("p", "storage-quota-copy", scope));
    if (storageLogic.quotaUnlimited(root)) {
      wrapper.append(node("p", "storage-quota-copy", "No account quota is set. Filesystem free is shared capacity, not space reserved for this user."));
    }
    if (typeof root.dataset === "string" && root.dataset) {
      wrapper.append(node("p", "storage-quota-dataset", `Dataset: ${root.dataset}${root.quotaKind && root.quotaKind !== "none" ? ` · ${root.quotaKind}` : ""}`));
    }
  } else {
    wrapper.append(node("p", "storage-quota-copy", "Filesystem accounting is unavailable. Usage, quota and free space are unknown, not zero or unlimited."));
  }
  return wrapper;
}

function renderStorageScanFreshness(user, totals, common = false) {
  const indexed = storageLogic.hasDucIndex(user);
  const stale = storageLogic.isStale(user, Date.now(), storageLogic.scanMaxAge(user, common));
  const freshness = node("span", "storage-freshness storage-scan-freshness");
  let badgeText = !user.storage ? "Awaiting index" : totals.knownRoots === 0 ? "Index unavailable"
    : totals.partial ? "Partial scan" : "Complete scan";
  if (indexed && totals.knownRoots > 0) {
    const unavailable = user.storage.roots.some((root) => !root || !["ok", "partial"].includes(root.state));
    badgeText = unavailable ? "Some indexes unavailable" : totals.partial ? "Completed index · skipped entries" : "Complete cached index";
  }
  if (stale && totals.knownRoots > 0) badgeText = indexed ? "Cached index needs refresh" : "Stale scan";
  freshness.append(node("span", `status-pill${stale || totals.partial ? " warning" : ""}`, badgeText),
    storageObserved(indexed ? storageLogic.indexObservedAt(user) : user.storage && user.storage.observedAt, "No complete index saved"));
  return freshness;
}

function storageBar(value, total) {
  const bar = node("span", "storage-bar");
  bar.setAttribute("aria-hidden", "true");
  bar.hidden = storageLogic.bytes(value) === null || storageLogic.bytes(total) === null;
  const fill = node("span", "storage-bar-fill");
  fill.style.width = `${storageLogic.barPercent(value, total)}%`;
  bar.append(fill);
  return bar;
}

function renderStorageDirectory(user, root, directory, rootBytes, partial, depth = 0, view = "") {
  const children = storageLogic.directories(directory);
  const key = storageKey(user.username, root.label, directory.path, view);
  const hasChildren = children.length > 0;
  const wrapper = hasChildren ? storageDisclosure(key, "storage-directory") : node("div", "storage-directory storage-leaf");
  const row = node(hasChildren ? "summary" : "div", "storage-directory-row");
  const identity = node("span", "storage-directory-identity");
  const name = node("span", "storage-directory-name", directory.name);
  name.title = directory.path;
  identity.append(name, storageBar(directory.allocatedBytes, rootBytes));
  row.append(identity, storageMetric("Allocated", directory.allocatedBytes, partial),
    storageMetric("Apparent", directory.apparentBytes, partial));
  wrapper.append(row);
  if (hasChildren) {
    const nested = node("div", "storage-directory-children");
    nested.append(node("p", "storage-directory-path", directory.path));
    // The service bounds the tree. Keep a client-side depth cap as well.
    if (depth < 6) {
      children.forEach((child) => nested.append(renderStorageDirectory(user, root, child, rootBytes, partial, depth + 1, view)));
    }
    if (directory.childrenTruncated || depth >= 6) {
      nested.append(node("p", "storage-retained-copy", "Largest children shown; additional directories are not retained in this snapshot."));
    }
    wrapper.append(nested);
  } else if (directory.childrenTruncated) {
    wrapper.append(node("p", "storage-retained-copy", "Deeper directories are not retained in this snapshot."));
  }
  return wrapper;
}

function renderStorageRoot(user, root, { view = "", label = titleCase(root.label), open = true, showFreshness = false } = {}) {
  const allocated = storageLogic.rootMeasurement(root, "allocatedBytes");
  const apparent = storageLogic.rootMeasurement(root, "apparentBytes");
  const partial = root.state !== "ok" || root.complete !== true;
  const key = storageKey(user.username, root.label, "", view);
  const wrapper = storageDisclosure(key, "storage-root", open);
  const summary = node("summary", "storage-root-summary");
  const identity = node("span", "storage-root-identity");
  identity.append(node("span", "storage-root-label", label), node("code", "storage-root-path", root.path || "Path unavailable"));
  if (showFreshness) {
    const indexedUser = { storage: user.storage ? { ...user.storage, roots: [root] } : null };
    identity.append(renderStorageScanFreshness(indexedUser, { knownRoots: allocated === null ? 0 : 1, partial }));
  }
  const progressHint = renderStorageProgressHint(root);
  if (progressHint) identity.append(progressHint);
  summary.append(identity, storageMetric("Allocated", allocated, partial), storageMetric("Apparent", apparent, partial));
  wrapper.append(summary);
  const content = node("div", "storage-root-content");
  if (root.label !== "common") {
    const progress = renderStorageIndexProgress(root);
    if (progress) content.append(progress);
  }
  if (root.scanner === "duc") {
    const indexCopy = node("p", "storage-root-meta", allocated === null && apparent === null
      ? "No completed Duc index is available. A background scan may be waiting or rebuilding; directory sizes are unknown, not zero."
      : partial
        ? "Duc cached index · completed readable-tree traversal with skipped entries at the time below. Sizes are lower bounds, not a stopped scan prefix."
        : "Duc cached index · complete traversal at the time below. Refreshes run in the background; this is not a live or atomic snapshot.");
    if (allocated !== null || apparent !== null) indexCopy.append(" ", storageObserved(root.indexedAt, "Index time unavailable"));
    content.append(indexCopy);
  }
  const limitReason = storageLogic.scanLimitText(root);
  if (allocated === null && apparent === null) {
    if (limitReason) content.append(node("p", "storage-root-meta", limitReason));
    content.append(node("p", "storage-empty", "This directory could not be measured. Its size is unknown, not zero."));
  } else {
    const entries = storageLogic.bytes(root.entries);
    const skipped = storageLogic.bytes(root.skippedEntries);
    const scanCopy = [];
    if (entries !== null) scanCopy.push(`${integerFormatter.format(entries)} entries measured`);
    if (skipped !== null && skipped > 0) scanCopy.push(`${integerFormatter.format(skipped)} entries skipped`);
    if (partial) scanCopy.push(root.scanner === "duc" ? "Completed index with omissions: sizes are lower bounds" : "Partial scan: sizes are lower bounds");
    if (limitReason) scanCopy.push(limitReason);
    if (scanCopy.length) content.append(node("p", "storage-root-meta", scanCopy.join(" · ")));
    const children = storageLogic.directories(root);
    if (children.length && (!partial || root.scanner === "duc")) {
      children.forEach((directory) => content.append(renderStorageDirectory(user, root, directory, allocated, partial, 0, view)));
      content.append(node("p", "storage-retained-copy", partial
        ? "Directories ranked by measured size; skipped entries can change this order. Files directly in this root are included in its measured total."
        : "Largest retained directories shown. Files directly in this root are included in its total."));
    } else {
      content.append(node("p", "storage-empty", partial && root.scanner !== "duc"
        ? "This older scan stopped before completion. Its prefix is not ranked as the largest directories; a complete index is needed."
        : "No directory breakdown is available; files may still contribute to this total."));
    }
  }
  wrapper.append(content);
  return wrapper;
}

function renderStorageShared() {
  const shared = storageStatus && storageStatus.shared;
  const quota = storageLogic.sharedQuotaRoot(shared);
  const wrapper = storageDisclosure(storageKey("host", "shared", "", "dataset"), "storage-user storage-common-card", true);
  const summary = node("summary", "storage-user-summary");
  const identity = node("span", "storage-user-identity");
  identity.append(node("span", "storage-username", "Dataset /shared"),
    node("span", "storage-account", "Live ZFS accounting"));
  const stale = storageLogic.quotaIsStale(shared);
  const known = storageLogic.quotaMeasurement(quota, "usedBytes") !== null;
  const freshness = node("span", "storage-freshness");
  freshness.append(node("span", `status-pill${stale || !known ? " warning" : ""}`,
    !known ? "Awaiting accounting" : stale ? "Stale accounting" : "ZFS accounting"),
    storageObserved(shared && shared.filesystemQuota && shared.filesystemQuota.observedAt, "No dataset report"));
  summary.append(identity, storageMetric("Live data", storageLogic.quotaMeasurement(quota, "datasetBytes")),
    storageMetric("Snapshots", storageLogic.quotaMeasurement(quota, "snapshotBytes")),
    storageMetric("Available", storageLogic.quotaFree(quota)), freshness);
  const content = node("div", "storage-user-content");
  const accounting = node("div", "storage-quota-metrics");
  accounting.append(storageMetric("Total used", storageLogic.quotaMeasurement(quota, "usedBytes")));
  for (const [label, field] of [["Child datasets", "childDatasetBytes"], ["Unused reservation", "reservationBytes"]]) {
    const value = storageLogic.quotaMeasurement(quota, field);
    if (value !== null && value > 0) accounting.append(storageMetric(label, value));
  }
  const accountingNotes = storageDisclosure(storageKey("host", "shared", "accounting", "notes"), "storage-dataset-notes");
  accountingNotes.append(node("summary", "", "Accounting details"), accounting,
    node("p", "storage-root-meta", "Snapshots belong to the dataset. Cached directory estimates below exclude snapshots and have independent index dates."));
  content.append(accountingNotes);
  content.append(sharedDirectoryBrowser.render({ users: storageStatus.users, search: storageSearch.value }));
  wrapper.append(summary, content);
  storageSharedRoot.replaceChildren(wrapper);
}

function renderStorageCommon() {
  const common = storageStatus && storageStatus.common;
  const quota = storageLogic.commonQuotaRoot(common);
  const root = storageLogic.commonRoot(common);
  const wrapper = storageDisclosure(storageKey("host", "common", "", "dataset"), "storage-user storage-common-card", false);
  const summary = node("summary", "storage-user-summary");
  const identity = node("span", "storage-user-identity");
  identity.append(node("span", "storage-username", "/common · host storage"),
    node("span", "storage-account", "Shared across accounts · read-only"));
  const progressHint = renderStorageProgressHint(root);
  if (progressHint) identity.append(progressHint);
  const stale = storageLogic.quotaIsStale(common);
  const known = storageLogic.quotaMeasurement(quota, "usedBytes") !== null;
  const freshness = node("span", "storage-freshness");
  freshness.append(node("span", `status-pill${stale || !known ? " warning" : ""}`,
    !known ? "Awaiting accounting" : stale ? "Stale accounting" : "ZFS accounting"),
    storageObserved(common && common.filesystemQuota && common.filesystemQuota.observedAt, "No quota report"));
  summary.append(identity, storageMetric("Total used", storageLogic.quotaMeasurement(quota, "usedBytes")),
    storageMetric("Snapshots", storageLogic.quotaMeasurement(quota, "snapshotBytes")),
    storageMetric(storageLogic.quotaUnlimited(quota) ? "Filesystem free" : "Available", storageLogic.quotaFree(quota)), freshness);
  wrapper.append(summary);
  const content = node("div", "storage-user-content");
  const progress = renderStorageIndexProgress(root);
  if (progress) content.append(progress);
  content.append(node("p", "storage-root-meta", "Total used includes live dataset data, snapshots, child datasets and unused reservation space. The ZFS components below are authoritative; the cached directory index measures only the accessible live tree and can differ. This is not a per-user quota. Shared filesystem free space is not reserved for this directory and is never added to account totals. No cleanup action is available here."));
  const components = node("div", "storage-quota-metrics");
  components.append(storageMetric("Live dataset", storageLogic.quotaMeasurement(quota, "datasetBytes")),
    storageTextMetric("Dataset quota", storageLogic.quotaLimitText(quota)));
  for (const [label, field] of [["Child datasets", "childDatasetBytes"], ["Unused reservation", "reservationBytes"]]) {
    const value = storageLogic.quotaMeasurement(quota, field);
    if (value !== null && value > 0) components.append(storageMetric(label, value));
  }
  content.append(components);
  if (quota && typeof quota.dataset === "string") content.append(node("p", "storage-quota-dataset", `Dataset: ${quota.dataset}`));
  const heading = node("div", "storage-breakdown-heading");
  const totals = { knownRoots: root && storageLogic.rootMeasurement(root, "allocatedBytes") !== null ? 1 : 0,
    partial: !root || root.state !== "ok" || root.complete !== true };
  heading.append(node("h3", "storage-breakdown-title", "Live directory breakdown · cached index"), renderStorageScanFreshness(common || {}, totals, true));
  content.append(heading);
  if (root) content.append(renderStorageRoot({ username: "host" }, root));
  else content.append(node("p", "storage-empty", "No complete /common directory index has been saved yet. Background indexing may still be running; directory sizes are unknown, not zero."));
  wrapper.append(content);
  storageCommonRoot.replaceChildren(wrapper);
}

function renderUserCleanup(user) {
  const wrapper = node("section", "storage-cleanup");
  const action = storageLogic.cleanupAction(cleanupStatus, user.username);
  const pending = cleanupPendingUsers.has(user.username) || cleanupUncertainUsers.has(user.username);
  const demo = Boolean(storageStatus && storageStatus.demo);
  const button = node("button", "quiet-button storage-cleanup-button", pending || action && action.state === "running"
    ? "Pruning uv cache…" : "Safe cleanup · uv cache");
  button.type = "button";
  button.dataset.cleanupUser = user.username;
  button.setAttribute("aria-label", `Prune unused uv cache entries for ${user.username}`);
  button.disabled = cleanupStatusUnavailable || !storageLogic.cleanupAvailable(cleanupStatus, user.username, demo, pending);
  button.addEventListener("click", () => startUserCleanup(user.username));
  const status = node("p", "storage-cleanup-status");
  status.dataset.cleanupStatusUser = user.username;
  status.setAttribute("role", "status");
  const cooldown = storageLogic.cleanupCooldown(action);
  if (cooldown > 0) cleanupCooldownPending = true;
  status.textContent = cleanupStatusText(user.username);
  wrapper.append(button, status, node("p", "storage-cleanup-scope", "Unused uv cache only. Cached environments may be rebuilt later. Project files, local virtual environments, build targets and history stay untouched; busy caches are skipped."));
  return wrapper;
}

function cleanupStatusText(username) {
  const action = storageLogic.cleanupAction(cleanupStatus, username);
  const pending = cleanupPendingUsers.has(username) || cleanupUncertainUsers.has(username);
  const cooldown = storageLogic.cleanupCooldown(action);
  return storageStatus && storageStatus.demo ? "Cleanup is disabled for preview data."
    : pending ? "Checking cleanup progress; apps will not be stopped."
    : action && action.state === "running" ? storageLogic.cleanupStateText(action)
    : cleanupStatusUnavailable ? "Cleanup availability could not be loaded. Checking again shortly."
    : cleanupErrors.has(username) ? cleanupErrors.get(username)
    : !cleanupStatus ? "Loading cleanup availability…"
    : !cleanupStatus.enabled ? "Cleanup is disabled on this host."
    : `${storageLogic.cleanupStateText(action)}${cooldown > 0 && action && action.state !== "running" ? ` Retry in ${cooldown}s.` : ""}`;
}

function updateCleanupControls() {
  storageUsersRoot.querySelectorAll("button[data-cleanup-user]").forEach((button) => {
    const username = button.dataset.cleanupUser;
    const action = storageLogic.cleanupAction(cleanupStatus, username);
    const pending = cleanupPendingUsers.has(username) || cleanupUncertainUsers.has(username);
    const disabled = cleanupStatusUnavailable || !storageLogic.cleanupAvailable(cleanupStatus, username, Boolean(storageStatus && storageStatus.demo), pending);
    if (button.disabled !== disabled) button.disabled = disabled;
    setText(button, pending || action && action.state === "running" ? "Pruning uv cache…" : "Safe cleanup · uv cache");
  });
  storageUsersRoot.querySelectorAll("[data-cleanup-status-user]").forEach((element) => setText(element, cleanupStatusText(element.dataset.cleanupStatusUser)));
}

async function fetchCleanup() {
  if (cleanupRequestPending || !storageStatus || storageStatus.demo || activeDashboardTab !== "storage" || document.hidden) return;
  cleanupRequestPending = true;
  cleanupLastFetchAt = Date.now();
  const revision = cleanupMutationRevision;
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 10000);
  try {
    const response = await fetch("/api/v1/cleanup", { cache: "no-store", credentials: "same-origin", mode: "same-origin",
      headers: { Accept: "application/json" }, signal: controller.signal });
    if (!response.ok) throw new Error("cleanup status failed");
    const snapshot = await response.json();
    if (!storageLogic.validCleanupSnapshot(snapshot)) throw new Error("invalid cleanup status");
    // A status response that raced a submitted mutation may predate the accepted action.
    if (revision !== cleanupMutationRevision) return;
    const completed = cleanupStatus && cleanupStatus.actions.some((previous) => previous.state === "running" &&
      snapshot.actions.some((action) => action.username === previous.username && action.state !== "running"));
    cleanupStatus = snapshot;
    cleanupStatusUnavailable = false;
    cleanupUncertainUsers.forEach((username) => cleanupErrors.delete(username));
    cleanupUncertainUsers.clear();
    renderStorage();
    if (completed) fetchStorage();
  } catch {
    // Preserve a running/uncertain state on network failure rather than offering a duplicate action.
    cleanupStatusUnavailable = true;
    renderStorage();
  } finally {
    window.clearTimeout(timeout);
    cleanupRequestPending = false;
  }
}

async function startUserCleanup(username) {
  const pending = cleanupPendingUsers.has(username) || cleanupUncertainUsers.has(username);
  if (cleanupStatusUnavailable || !storageLogic.cleanupAvailable(cleanupStatus, username, Boolean(storageStatus && storageStatus.demo), pending) ||
    !storageStatus.users.some((user) => user.username === username)) return;
  const request = storageLogic.cleanupRequest(username);
  if (!request || !window.confirm(`Prune unused uv cache entries for ${username}?\n\nOnly this user's uv cache is pruned. Cached environments may be recreated later. Project files, local virtual environments, build targets and history are untouched. Busy caches are skipped; no apps are stopped.`)) return;
  cleanupPendingUsers.add(username);
  cleanupMutationRevision += 1;
  cleanupErrors.delete(username);
  renderStorage();
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 15000);
  try {
    const response = await fetch(request.url, { ...request.options, signal: controller.signal });
    if (!response.ok) {
      cleanupErrors.set(username, response.status === 429 || response.status === 409
        ? "Cleanup is rate-limited or the workers are busy. Try again in a minute."
        : "Cleanup request was not accepted. No apps were stopped.");
      return;
    }
    const action = await response.json();
    if (!storageLogic.validCleanupAction(action) || action.username !== username) throw new Error("invalid cleanup action");
    cleanupStatus = { ...cleanupStatus, actions: cleanupStatus.actions.filter((entry) => entry.username !== username).concat(action) };
    screenReaderStatus.textContent = `uv cache cleanup started for ${username}.`;
  } catch {
    cleanupUncertainUsers.add(username);
    cleanupErrors.set(username, "Request status unknown. Checking the server before allowing another cleanup.");
  } finally {
    window.clearTimeout(timeout);
    cleanupMutationRevision += 1;
    cleanupPendingUsers.delete(username);
    renderStorage();
    fetchCleanup();
  }
}

function pollCleanup() {
  if (activeDashboardTab !== "storage" || document.hidden || storageStatus && storageStatus.demo) return;
  if (cleanupStatusUnavailable || cleanupUncertainUsers.size || cleanupStatus && cleanupStatus.actions.some((action) =>
    action.state === "running" || storageLogic.cleanupCooldown(action) > 0)) fetchCleanup();
  else if (cleanupCooldownPending) {
    cleanupCooldownPending = false;
    renderStorage();
  }
}

function renderStorageUser(user) {
  const totals = storageLogic.userTotals(user);
  const homeQuota = storageLogic.quotaRoot(user, "home");
  const sharedQuota = storageLogic.quotaRoot(user, "shared");
  const sharedRoot = storageLogic.roots(user).find((root) => root.label === "shared");
  const sharedBytes = storageLogic.rootMeasurement(sharedRoot, "allocatedBytes");
  const sharedMetric = storageMetric("Shared directory", sharedBytes, sharedRoot && sharedRoot.state === "partial");
  const sharedIndexStale = storageLogic.isStale({ storage: { ...user.storage, roots: sharedRoot ? [sharedRoot] : [] } });
  sharedMetric.append(node("span", "storage-observed", sharedBytes === null ? "No completed index" : sharedIndexStale ? "Stale index" : "Cached index"));
  if (sharedBytes !== null) sharedMetric.append(storageObserved(sharedRoot.scanner === "duc" ? sharedRoot.indexedAt : user.storage.observedAt, "Index date unavailable"));
  const quotaKnown = [homeQuota, sharedQuota].some((root) => storageLogic.quotaMeasurement(root, "usedBytes") !== null);
  const quotaStale = storageLogic.quotaIsStale(user);
  const wrapper = storageDisclosure(storageKey(user.username, "user"), "storage-user");
  const summary = node("summary", "storage-user-summary");
  const identity = node("span", "storage-user-identity");
  identity.append(node("span", "storage-username", user.username));
  const email = user.account && typeof user.account.email === "string" ? user.account.email : "";
  identity.append(node("span", "storage-account", email || "No current OpenAI account reported"));
  storageLogic.roots(user).forEach((root) => {
    const progressHint = renderStorageProgressHint(root, true);
    if (progressHint) identity.append(progressHint);
  });
  const biggest = storageLogic.largestDirectory(user);
  if (biggest) {
    const label = storageLogic.hasDucIndex(user) ? "Largest indexed directory" : "Largest directory in complete scans";
    const path = biggest.entry.path.startsWith("/") ? biggest.entry.path
      : `${biggest.root.path || `/${biggest.root.label}/${user.username}`}/${biggest.entry.path}`;
    identity.append(node("span", "storage-biggest", `${label}: ${path} · ${storageLogic.formatBytes(biggest.entry.allocatedBytes)}`));
  }
  const freshness = node("span", "storage-freshness storage-quota-freshness");
  const badgeText = !user.filesystemQuota ? "Awaiting quota" : !quotaKnown ? "Quota unavailable" : quotaStale ? "Stale quota" : "ZFS accounting";
  freshness.append(node("span", `status-pill${quotaStale || !quotaKnown ? " warning" : ""}`, badgeText),
    storageObserved(user.filesystemQuota && user.filesystemQuota.observedAt, "No quota report"));
  summary.append(identity, sharedMetric,
    storageMetric("Shared user-owned", storageLogic.quotaMeasurement(sharedQuota, "usedBytes")),
    storageMetric("Home ZFS used", storageLogic.quotaMeasurement(homeQuota, "usedBytes")), freshness);
  wrapper.append(summary);
  const content = node("div", "storage-user-content");
  if (user.role === "anchor") content.append(node("p", "storage-root-meta", "Tracker-only account"));
  content.append(renderUserCleanup(user));
  const quotaRoots = node("div", "storage-quota-roots");
  quotaRoots.append(renderFilesystemQuota(user, "home"), renderFilesystemQuota(user, "shared"));
  content.append(quotaRoots);
  const scanHeading = node("div", "storage-breakdown-heading");
  scanHeading.append(node("h3", "storage-breakdown-title", "Directory breakdown · cached index"), renderStorageScanFreshness(user, totals));
  content.append(scanHeading);
  const roots = storageLogic.roots(user);
  if (roots.length) {
    roots.filter((root) => root.label !== "shared").forEach((root) => content.append(renderStorageRoot(user, root)));
    if (sharedRoot) {
      const browse = node("button", "quiet-button storage-browse-shared", `Browse /shared/${user.username} above ↑`);
      browse.type = "button";
      browse.addEventListener("click", () => {
        storageSearch.value = "";
        const shared = storageSharedRoot.querySelector("details");
        if (shared) shared.open = true;
        sharedDirectoryBrowser.navigate(user.username);
        storageSharedRoot.scrollIntoView({ block: "start", behavior: scrollBehavior(true) });
        sharedDirectoryBrowser.restoreFocus();
      });
      content.append(browse);
    }
    if (!roots.some((root) => root.label === "home") || !roots.some((root) => root.label === "shared")) {
      content.append(node("p", "storage-root-meta", "A configured directory is missing from this snapshot; its size is unknown."));
    }
  } else {
    content.append(node("p", "storage-empty", "No complete storage index has been saved for this user yet. Background indexing runs independently of this page; missing sizes are unknown, not zero."));
  }
  wrapper.append(content);
  return wrapper;
}

function renderStorage(force = false) {
  if (!storageStatus || document.hidden || activeDashboardTab !== "storage") return;
  const signature = renderLogic.storageSignature(storageStatus);
  const cleanupSignature = cleanupRenderSignature();
  if (!force && signature === lastStorageSignature && cleanupSignature === lastCleanupSignature &&
    storageSearch.value === lastStorageSearch && Date.now() - storageLastRenderAt < 60000) return;
  storageDisclosures().forEach((details) => {
    storageDisclosureState.set(details.dataset.storageKey, details.open);
  });
  const focused = document.activeElement;
  const focusedKey = focused && focused.tagName === "SUMMARY" && focused.parentElement
    ? focused.parentElement.dataset.storageKey : null;
  const focusedCleanupUser = focused && focused.dataset ? focused.dataset.cleanupUser : null;
  const focusedSharedToggle = focused && focused.dataset && focused.dataset.sharedDirectoryToggle === "true";
  const focusedInShared = focused && storageSharedRoot.contains(focused);
  renderStorageShared();
  renderStorageCommon();
  const users = storageLogic.selectUsers(storageStatus.users, storageSearch.value, storageSort.value);
  const fragment = document.createDocumentFragment();
  users.forEach((user) => fragment.append(renderStorageUser(user)));
  if (!users.length) fragment.append(node("p", "storage-empty", storageSearch.value.trim()
    ? "No users match this username, account or directory." : "No users are configured for storage reporting."));
  storageUsersRoot.replaceChildren(fragment);
  const total = storageLogic.selectUsers(storageStatus.users, "").length;
  const sortLabel = { "shared-directory": "shared directories", "shared-owned": "shared user-owned usage", home: "home ZFS usage" }[storageSort.value] || "shared directories";
  storageCount.replaceChildren(node("span", "", `${storageSearch.value.trim() ? `${users.length} of ${total}` : total} users`),
    node("span", "storage-request-context", ` · largest ${sortLabel} first`));
  storageDemoBanner.hidden = !storageStatus.demo;
  storageLastRenderAt = Date.now();
  lastStorageSignature = signature;
  lastCleanupSignature = cleanupSignature;
  lastStorageSearch = storageSearch.value;
  storageProgressRenderedStates.clear();
  storageLogic.snapshotProgressRoots(storageStatus).forEach((root) => {
    const progress = storageLogic.indexProgress(root, storageLastRenderAt);
    if (progress) storageProgressRenderedStates.set(root.path, progress.state);
  });
  sharedDirectoryBrowser.restoreFocus();
  if (focusedKey) {
    const target = storageDisclosureFocusTarget(focusedKey, focusedInShared);
    if (target) target.focus({ preventScroll: true });
  } else if (focusedSharedToggle) {
    const target = sharedDirectoryFocusTarget();
    if (target) target.focus({ preventScroll: true });
  } else if (focusedCleanupUser) {
    const target = Array.from(storageUsersRoot.querySelectorAll("button[data-cleanup-user]"))
      .find((button) => button.dataset.cleanupUser === focusedCleanupUser);
    if (target && !target.disabled) target.focus({ preventScroll: true });
    else if (target) target.closest("details.storage-user").querySelector("summary").focus({ preventScroll: true });
  }
}

function cleanupRenderSignature() {
  return JSON.stringify([renderLogic.storageSignature(cleanupStatus), cleanupStatusUnavailable, Array.from(cleanupPendingUsers),
    Array.from(cleanupUncertainUsers), Array.from(cleanupErrors)]);
}

async function fetchStorage() {
  if (storageRequestPending || activeDashboardTab !== "storage" || document.hidden) return;
  // Re-evaluate accounting age at minute cadence even on a failed refresh;
  // fast progress requests do not repaint the cached tree redundantly.
  if (storageStatus && Date.now() - storageLastRenderAt >= 60000) renderStorage();
  storageRequestPending = true;
  storageLastFetchAt = Date.now();
  storageRefresh.disabled = true;
  storageUsersRoot.setAttribute("aria-busy", "true");
  storageRequestStatus.textContent = "Loading cached snapshot…";
  const controller = new AbortController();
  const timeout = window.setTimeout(() => controller.abort(), 15000);
  try {
    const response = await fetch("/api/v1/storage", { cache: "no-store", headers: { Accept: "application/json" }, signal: controller.signal });
    if (!response.ok) throw new Error("storage request failed");
    const snapshot = await response.json();
    if (!storageLogic.validSnapshot(snapshot)) throw new Error("invalid storage snapshot");
    if (!storageStatus || Date.parse(snapshot.generatedAt) >= Date.parse(storageStatus.generatedAt)) storageStatus = snapshot;
    if (renderLogic.storageSignature(storageStatus) !== lastStorageSignature || cleanupRenderSignature() !== lastCleanupSignature) renderStorage();
    if (Date.now() - cleanupLastFetchAt >= 60000) fetchCleanup();
    storageRequestStatus.replaceChildren(node("span", "", `Snapshot ${relativeTime(storageStatus.generatedAt)}`),
      node("span", "storage-request-context", ` · ${storageLogic.storagePollInterval(storageStatus) === 5000
        ? "Index progress refreshes every 5s" : "ZFS accounting and indexes refresh independently"}`));
  } catch {
    storageRequestStatus.textContent = storageStatus
      ? "Snapshot refresh unavailable. Previously loaded accounting and scans are still shown."
      : "Storage snapshot unavailable. Try refreshing in a moment.";
    if (!storageStatus) storageUsersRoot.replaceChildren(node("p", "storage-empty", "No cached storage information is available yet. Sizes are unknown, not zero."));
  } finally {
    window.clearTimeout(timeout);
    storageRequestPending = false;
    storageRefresh.disabled = false;
    storageUsersRoot.setAttribute("aria-busy", "false");
  }
}

function expireStorageProgressHeartbeat() {
  // Expire old running heartbeats locally even if the next request fails.
  const now = Date.now();
  const changed = storageLogic.snapshotProgressRoots(storageStatus).some((root) => {
    const progress = storageLogic.indexProgress(root, now);
    return progress && ["indexing", "exporting"].includes(root.indexProgress.state) &&
      progress.state === "interrupted" && storageProgressRenderedStates.get(root.path) !== "interrupted";
  });
  if (changed) renderStorage(true);
}

function pollStorage() {
  if (activeDashboardTab !== "storage" || document.hidden) return;
  expireStorageProgressHeartbeat();
  if (storageRequestPending) return;
  if (Date.now() - storageLastFetchAt >= storageLogic.storagePollInterval(storageStatus)) fetchStorage();
}

function setDashboardTab(tab, updateHash = false) {
  activeDashboardTab = tab === "storage" ? "storage" : "capacity";
  const showStorage = activeDashboardTab === "storage";
  capacityTab.setAttribute("aria-selected", String(!showStorage));
  storageTab.setAttribute("aria-selected", String(showStorage));
  capacityTab.tabIndex = showStorage ? -1 : 0;
  storageTab.tabIndex = showStorage ? 0 : -1;
  capacityPanel.hidden = showStorage;
  storagePanel.hidden = !showStorage;
  capacityFooter.hidden = showStorage;
  storageFooter.hidden = !showStorage;
  demoBanner.hidden = showStorage || !currentStatus || !currentStatus.demo;
  if (updateHash) window.history.replaceState(null, "", `${window.location.pathname}${window.location.search}#${activeDashboardTab}`);
  if (showStorage) fetchStorage();
  else {
    renderCapacity();
    fetchStatus();
    fetchHistory();
  }
  capacityScheduler.visibilityChanged();
  updateClockText();
}

[capacityTab, storageTab].forEach((tab, index, tabs) => {
  tab.addEventListener("click", () => setDashboardTab(index === 1 ? "storage" : "capacity", true));
  tab.addEventListener("keydown", (event) => {
    const destination = event.key === "Home" ? 0 : event.key === "End" ? 1
      : event.key === "ArrowRight" ? (index + 1) % tabs.length
      : event.key === "ArrowLeft" ? (index + tabs.length - 1) % tabs.length : null;
    if (destination === null) return;
    event.preventDefault();
    tabs[destination].focus();
    setDashboardTab(destination === 1 ? "storage" : "capacity", true);
  });
});
accountSearch.addEventListener("input", renderCapacity);
ACCOUNT_SORT_COLUMNS.forEach((column) => {
  const option = node("option", "", column.label);
  option.value = column.key;
  accountColumnPicker.append(option);
});
accountColumnPicker.addEventListener("change", () => {
  accountColumnSort = accountColumnPicker.value === "default" ? [] : accountLogic.nextColumnSort(accountColumnSort, accountColumnPicker.value);
  renderCapacity();
  screenReaderStatus.textContent = columnSortAnnouncement("Account overview", ACCOUNT_SORT_COLUMNS, accountColumnSort);
});
accountSortReverse.addEventListener("click", () => {
  if (!accountColumnSort.length) return;
  accountColumnSort = accountLogic.nextColumnSort(accountColumnSort, accountColumnSort[0].key);
  renderCapacity();
  screenReaderStatus.textContent = columnSortAnnouncement("Account overview", ACCOUNT_SORT_COLUMNS, accountColumnSort);
});
accountsRoot.addEventListener("click", (event) => {
  if (event.target.closest("button, a, input, select, summary")) return;
  const row = event.target.closest("tr[data-account-key]");
  if (row) selectAccount(row.dataset.accountKey, true, true);
});
accountsRoot.addEventListener("keydown", (event) => {
  if (event.ctrlKey || event.metaKey || event.altKey || !event.target.matches("button[data-account-select]")) return;
  const buttons = Array.from(accountsRoot.querySelectorAll("button[data-account-select]"));
  const index = buttons.indexOf(event.target);
  const destination = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1
    : ["ArrowDown", "j"].includes(event.key) ? Math.min(buttons.length - 1, index + 1)
    : ["ArrowUp", "k"].includes(event.key) ? Math.max(0, index - 1) : null;
  if (destination === null || !buttons[destination]) return;
  event.preventDefault();
  selectAccount(buttons[destination].dataset.accountSelect, true);
});
document.addEventListener("keydown", (event) => {
  if (event.ctrlKey || event.metaKey || event.altKey || event.target.closest("input, select, textarea, [contenteditable=true]")) return;
  if (event.key === "1" || event.key === "2") {
    event.preventDefault();
    setDashboardTab(event.key === "1" ? "capacity" : "storage", true);
    (event.key === "1" ? capacityTab : storageTab).focus();
  } else if (event.key === "/") {
    event.preventDefault();
    (activeDashboardTab === "storage" ? storageSearch : accountSearch).focus();
  }
});
function applyDashboardPalette(value) {
  const palette = ["graphite", "amber", "paper"].includes(value) ? value : "graphite";
  document.documentElement.dataset.dashboardPalette = palette;
  dashboardPalette.value = palette;
}
try { applyDashboardPalette(window.localStorage.getItem("codex-dashboard-palette")); } catch (_) { applyDashboardPalette("graphite"); }
dashboardPalette.addEventListener("change", () => {
  applyDashboardPalette(dashboardPalette.value);
  try { window.localStorage.setItem("codex-dashboard-palette", dashboardPalette.value); } catch (_) { /* Preferences remain usable without browser storage. */ }
});
storageSearch.addEventListener("input", renderStorage);
storageSort.addEventListener("change", () => renderStorage(true));
storageRefresh.addEventListener("click", fetchStorage);
window.addEventListener("hashchange", () => setDashboardTab(storageLogic.tabFromHash(window.location.hash)));
document.addEventListener("visibilitychange", () => {
  capacityScheduler.visibilityChanged();
  if (document.hidden) return;
  updateClockText();
  if (activeDashboardTab === "storage") fetchStorage();
  else {
    render();
    fetchStatus();
    fetchHistory();
  }
});

[userMappingSection, timelineSection].filter(Boolean).forEach((section) => {
  section.addEventListener("toggle", () => { if (section.open) renderCapacity(); });
});

earlierButton.addEventListener("click", () => {
  if (timelineRange) {
    timelineRoot.scrollBy({ left: -7 * timelineRange.dayWidth, behavior: scrollBehavior(true) });
  }
});

nowButton.addEventListener("click", () => setTimelineToNow(true));

localunitarityFilter.addEventListener("change", () => {
  localunitarityOnly = localunitarityFilter.checked;
  renderCapacity();
  screenReaderStatus.textContent = `${selectionCount.textContent}. ${localunitarityOnly
    ? "Localunitarity Gmail filter enabled."
    : "All Codex accounts shown."}`;
});

dummyUserFilter.addEventListener("change", () => {
  hideDummyUsers = dummyUserFilter.checked;
  renderCapacity();
  screenReaderStatus.textContent = `${userMappingCount.textContent}. Dummy users ${hideDummyUsers ? "hidden" : "shown"}.`;
});

sortModeButton.addEventListener("click", () => {
  sortMode = sortMode === "priority" ? "alphabetical" : "priority";
  accountColumnSort = [];
  userColumnSort = [];
  renderCapacity();
  screenReaderStatus.textContent = sortMode === "priority"
    ? `Priority sorting enabled by ${priorityBasis === "reset" ? "soonest weekly reset" : "most quota remaining"}.`
    : "Alphabetical sorting enabled.";
});

priorityBasisInputs.forEach((input) => {
  input.addEventListener("change", () => {
    if (!input.checked) {
      return;
    }
    priorityBasis = input.value === "reset" ? "reset" : "remaining";
    accountColumnSort = [];
    userColumnSort = [];
    renderCapacity();
    screenReaderStatus.textContent = `Priority ordering now uses ${priorityBasis === "reset"
      ? "soonest weekly reset"
      : "most quota remaining"}.`;
  });
});

timelineRoot.addEventListener("keydown", (event) => {
  if (!timelineRange) {
    return;
  }
  const movements = {
    ArrowLeft: -timelineRange.dayWidth,
    ArrowRight: timelineRange.dayWidth,
    PageUp: -7 * timelineRange.dayWidth,
    PageDown: 7 * timelineRange.dayWidth,
  };
  if (movements[event.key] !== undefined) {
    event.preventDefault();
    timelineRoot.scrollBy({ left: movements[event.key], behavior: scrollBehavior(true) });
  }
});

if ("ResizeObserver" in window) {
  let resizeTimer = null;
  new ResizeObserver(() => {
    window.clearTimeout(resizeTimer);
    resizeTimer = window.setTimeout(() => {
      if (currentStatus) render();
    }, 100);
  }).observe(timelineRoot);
}

setDashboardTab(storageLogic.tabFromHash(window.location.hash));
connectEvents();
window.setInterval(updateClockText, 1000);
window.setInterval(fetchStatus, 60000);
window.setInterval(fetchHistory, 60000);
window.setInterval(pollStorage, 5000);
window.setInterval(pollCleanup, 3000);
