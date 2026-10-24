"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const logic = require("./static/assets/storage_logic.js");
const source = fs.readFileSync(path.join(__dirname, "static/assets/storage_browser.js"), "utf8");
const NOW = Date.parse("2026-10-24T12:00:00Z");
const RECENT = "2026-10-24T11:00:00Z";

// A small DOM harness exercises the public browser API, mounting and focus.
// It intentionally rejects HTML parsing; reported names must stay plain text.
class Element {
  constructor(tag, document) {
    this.tagName = tag.toUpperCase();
    this.ownerDocument = document;
    this.children = [];
    this.parentNode = null;
    this.dataset = {};
    this.style = {};
    this.attributes = {};
    this.listeners = {};
    this.className = "";
    this.hidden = false;
    this.text = "";
  }
  set innerHTML(_) { throw new Error("HTML parsing is forbidden in this harness"); }
  set textContent(value) {
    this.replaceChildren();
    this.text = String(value);
  }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(""); }
  append(...items) {
    for (const child of items) {
      assert.ok(child instanceof Element, "append receives DOM nodes");
      if (child.parentNode) child.remove();
      child.parentNode = this;
      this.children.push(child);
    }
  }
  replaceChildren(...items) {
    for (const child of [...this.children]) child.remove();
    this.text = "";
    this.append(...items);
  }
  remove() {
    if (!this.parentNode) return;
    if (this.contains(this.ownerDocument.activeElement)) this.ownerDocument.activeElement = this.ownerDocument.body;
    this.parentNode.children = this.parentNode.children.filter((child) => child !== this);
    this.parentNode = null;
  }
  contains(element) { return this === element || this.children.some((child) => child.contains(element)); }
  get isConnected() { return this === this.ownerDocument.body || Boolean(this.parentNode && this.parentNode.isConnected); }
  setAttribute(name, value) { this.attributes[name] = String(value); }
  getAttribute(name) { return this.attributes[name] ?? null; }
  matches(selector) {
    if (selector === "[data-storage-browser-focus]") return this.dataset.storageBrowserFocus !== undefined;
    if (selector.startsWith(".")) return this.className.split(/\s+/).includes(selector.slice(1));
    return this.tagName === selector.toUpperCase();
  }
  closest(selector) { return this.matches(selector) ? this : this.parentNode && this.parentNode.closest(selector); }
  querySelectorAll(selector) {
    return this.children.flatMap((child) => [...(child.matches(selector) ? [child] : []), ...child.querySelectorAll(selector)]);
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  addEventListener(type, handler) { (this.listeners[type] ||= []).push(handler); }
  dispatch(type, fields = {}) {
    const event = { type, target: this, ...fields };
    for (let element = this; element; element = element.parentNode) {
      for (const handler of element.listeners[type] || []) handler(event);
    }
  }
  focus() {
    const old = this.ownerDocument.activeElement;
    if (old === this) return;
    if (old) old.dispatch("focusout", { relatedTarget: this });
    this.ownerDocument.activeElement = this;
    this.dispatch("focusin", { relatedTarget: old });
  }
  click() { this.focus(); this.dispatch("click"); }
}

function harness(initialUsers = [], initialSearch = "", { mobile = false } = {}) {
  const document = { createElement: (tag) => new Element(tag, document) };
  document.body = document.createElement("body");
  document.documentElement = document.body;
  document.activeElement = document.body;
  const container = document.createElement("div");
  const searchInput = document.createElement("input");
  document.body.append(container, searchInput);
  class Clock extends Date { static now() { return NOW; } }
  const context = vm.createContext({ document, StorageLogic: logic, Date: Clock, matchMedia: () => ({ matches: mobile }) });
  context.window = context;
  vm.runInContext(source, context);
  let users = initialUsers;
  let search = initialSearch;
  const navigations = [];
  let root;
  const browser = context.StorageBrowser.create({ onNavigate(selection) { navigations.push({ ...selection }); mount(); } });
  function mount() {
    const next = browser.render({ users, search });
    container.replaceChildren(next);
    root = next;
    browser.restoreFocus();
    return root;
  }
  return {
    browser, document, searchInput, navigations, container,
    get root() { return root; },
    mount,
    setMobile(value) { mobile = value; },
    refresh(nextUsers = users, nextSearch = search) { users = nextUsers; search = nextSearch; return mount(); },
  };
}

function directory(name, allocatedBytes, directories = [], extra = {}) {
  return { name: name.split("/").at(-1), path: name, allocatedBytes, apparentBytes: allocatedBytes * 2, directories, ...extra };
}

function user(username, allocatedBytes, extraRoot = {}, extraUser = {}) {
  return { username, storage: { schemaVersion: 1, observedAt: "2026-10-24T12:00:00Z", roots: [{
    label: "shared", path: `/shared/${username}`, scanner: "duc", state: "ok", complete: true, entries: 1, skippedEntries: 0,
    allocatedBytes, apparentBytes: allocatedBytes * 2, indexedAt: RECENT, directories: [], ...extraRoot,
  }] }, ...extraUser };
}

function rows(h) { return h.root.querySelector("tbody").children; }
function rowNames(h) { return rows(h).map((row) => row.querySelector("button").textContent); }
function clickRow(h, name) {
  const row = rows(h).find((row) => row.querySelector("button").textContent === `${name}/`);
  assert.ok(row, `expected row ${name}`);
  row.querySelector("button").click();
}
function currentCrumb(h) {
  return h.root.querySelector(".storage-browser-breadcrumb").querySelectorAll("button").find((item) => item.getAttribute("aria-current") === "location");
}
function up(h) { h.root.querySelector(".storage-browser-controls").querySelector("button").click(); }
function mobileRows(h) { return h.root.querySelector(".storage-browser-mobile-list").querySelectorAll("details"); }
function mobileRow(h, name) {
  const row = mobileRows(h).find((item) => item.querySelector(".storage-browser-mobile-name").textContent === `${name}/`);
  assert.ok(row, `expected mobile row ${name}`);
  return row;
}

test("shared overview ranks configured directories, keeps zero distinct from unknown, and limits the first view to eight", () => {
  const users = [user("zero", 0), { username: "missing" }, ...Array.from({ length: 9 }, (_, i) => user(`person-${i}`, i + 1))];
  const h = harness(users);
  h.mount();
  assert.deepEqual(rowNames(h), ["person-8/", "person-7/", "person-6/", "person-5/", "person-4/", "person-3/", "person-2/", "person-1/"]);
  assert.match(h.root.textContent, /8 of 11/);
  h.root.querySelector(".storage-browser-controls").querySelector("button").click();
  assert.equal(rows(h).length, 11);
  assert.deepEqual(rowNames(h).slice(-2), ["zero/", "missing/"]);
  const [zero, missing] = rows(h).slice(-2);
  assert.equal(zero.children[1].textContent, "0 B");
  assert.equal(missing.children[1].textContent, "Unknown");
  assert.equal(missing.querySelector(".storage-browser-bar").hidden, true);
  assert.equal(zero.querySelector(".storage-browser-bar").hidden, false);
  const keys = h.root.querySelectorAll("[data-storage-browser-focus]").map((item) => item.dataset.storageBrowserFocus);
  assert.equal(new Set(keys).size, keys.length);
});

test("search finds /shared/username even with a missing or incorrectly scoped root", () => {
  const wrong = user("wrong", 900, { path: "/shared/somebody-else", directories: [directory("private", 900)] });
  const h = harness([{ username: "missing" }, wrong], "/shared/missing");
  h.mount();
  assert.deepEqual(rowNames(h), ["missing/"]);
  clickRow(h, "missing");
  assert.equal(currentCrumb(h).textContent, "missing");
  assert.equal(rows(h).length, 0);
  assert.match(h.root.textContent, /unknown, not zero/);
  h.browser.navigate();
  h.refresh([wrong], "/shared/wrong");
  assert.equal(rows(h)[0].children[1].textContent, "Unknown");
  clickRow(h, "wrong");
  assert.equal(rows(h).length, 0);
  assert.doesNotMatch(h.root.textContent, /private/);
});

test("bars use the largest cached allocation in this view, with no home, quota or physical total mixing", () => {
  const large = user("large", 100);
  large.storage.roots.unshift({ label: "home", path: "/home/large", state: "ok", complete: true, allocatedBytes: 100000 });
  large.filesystemQuota = { schemaVersion: 1, roots: [{ label: "shared", scope: "user", state: "ok", usedBytes: 999999 }] };
  const h = harness([large, user("small", 25)]);
  h.mount();
  assert.deepEqual(rows(h).map((row) => row.querySelector(".storage-browser-bar-fill").style.width), ["100%", "25%"]);
  assert.match(h.root.textContent, /largest matching user directory in this view \(100 B\)/);
  assert.match(h.root.textContent, /not percentages of live ZFS/);
  assert.doesNotMatch(h.root.textContent, /125 B|100,000|999,999/);
  assert.deepEqual(h.root.querySelectorAll("th").map((th) => th.textContent), ["Directory", "Allocated", "Apparent"]);
});

test("navigation resolves root-relative paths before first render and browses exactly one retained level", () => {
  const data = user("alice", 100, { directories: [directory("project", 80, [directory("project/cache", 50, [directory("project/cache/deep", 20)])]), directory("other", 10)] });
  const h = harness([data]);
  h.browser.navigate("alice", "project/cache");
  assert.equal(currentCrumb(h).textContent, "cache");
  assert.deepEqual(rowNames(h), ["deep/"]);
  up(h);
  assert.deepEqual(rowNames(h), ["cache/"]);
  assert.equal(h.document.activeElement.textContent, "cache/");
  up(h);
  assert.deepEqual(rowNames(h), ["project/", "other/"]);
  up(h);
  assert.deepEqual(rowNames(h), ["alice/"]);
  h.browser.navigate("alice", "/shared/alice/project");
  assert.equal(currentCrumb(h).textContent, "project");
  assert.deepEqual(rowNames(h), ["cache/"]);
  h.browser.navigate("alice", "/shared/someone-else/project");
  assert.equal(currentCrumb(h).textContent, "alice");
});

test("selection survives snapshot reordering and falls back to a retained ancestor when a subtree is pruned", () => {
  const alice = user("alice", 100, { directories: [directory("project", 80, [directory("project/cache", 50)])] });
  const h = harness([alice, user("bob", 1)]);
  h.mount();
  h.browser.navigate("alice", "project/cache");
  const before = h.navigations.length;
  const reordered = structuredClone(alice);
  reordered.storage.roots[0].allocatedBytes = 1;
  h.refresh([user("bob", 10000), reordered]);
  assert.equal(currentCrumb(h).textContent, "cache");
  reordered.storage.roots[0].directories[0].directories = [];
  reordered.storage.roots[0].directories[0].childrenTruncated = true;
  h.refresh([user("bob", 10000), reordered]);
  assert.equal(currentCrumb(h).textContent, "project");
  assert.match(h.root.textContent, /nearest retained parent/);
  assert.match(h.root.textContent, /Deeper directories are not retained/);
  assert.equal(h.navigations.length, before, "refresh fallback does not recursively notify the parent");
  assert.equal(h.document.activeElement, currentCrumb(h));
  h.refresh([user("bob", 10000)]);
  assert.equal(currentCrumb(h).textContent, "/shared");
  assert.deepEqual(rowNames(h), ["bob/"]);
});

test("filter removal falls back to /shared without moving the external search focus", () => {
  const users = [user("alice", 20), user("bob", 10)];
  const h = harness(users);
  h.mount();
  clickRow(h, "alice");
  h.searchInput.focus();
  h.refresh(users, "bob");
  assert.equal(currentCrumb(h).textContent, "/shared");
  assert.deepEqual(rowNames(h), ["bob/"]);
  assert.equal(h.document.activeElement, h.searchInput);
  h.refresh(users, "no-match");
  assert.match(h.root.textContent, /No shared directories match/);
  h.refresh(users, "");
  assert.equal(currentCrumb(h).textContent, "/shared");
  assert.deepEqual(rowNames(h), ["alice/", "bob/"]);
});

test("usable partial Duc indexes qualify all sizes as lower bounds, while stopped prefixes stay unbrowsable", () => {
  const lower = user("partial", 100, { state: "partial", complete: false, skippedEntries: 3, directories: [directory("cache", 80)] });
  const h = harness([lower]);
  h.mount();
  assert.equal(rows(h)[0].children[1].textContent, "≥ 100 B");
  clickRow(h, "partial");
  assert.equal(rows(h)[0].children[1].textContent, "≥ 80 B");
  assert.equal(rows(h)[0].children[2].textContent, "≥ 160 B");
  assert.match(h.root.textContent, /3 entries skipped/);
  const stopped = user("partial", 100, { state: "partial", complete: false, scanLimit: "time_limit", directories: [directory("prefix", 90)] });
  h.refresh([stopped]);
  assert.equal(rows(h).length, 0);
  assert.match(h.root.textContent, /Unknown allocated/);
  assert.match(h.root.textContent, /Scan time limit reached/);
  assert.doesNotMatch(h.root.textContent, /prefix\//);
  const legacy = user("partial", 100, { scanner: undefined, state: "partial", complete: false, entries: 10, directories: [directory("prefix", 90)] });
  h.refresh([legacy]);
  assert.match(h.root.textContent, /≥ 100 B allocated/);
  assert.match(h.root.textContent, /older scan stopped before completion/);
  assert.equal(rows(h).length, 0);
});

test("truncated and leaf indexes describe absent breakdowns without inventing files or empty directories", () => {
  const data = user("alice", 100, { directories: [directory("pruned", 80, [], { childrenTruncated: true }), directory("leaf", 10)] });
  const h = harness([data]);
  h.mount();
  h.browser.navigate("alice", "pruned");
  assert.equal(rows(h).length, 0);
  assert.match(h.root.textContent, /Deeper directories are not retained/);
  assert.match(h.root.textContent, /files are not listed/);
  h.browser.navigate("alice", "leaf");
  assert.equal(rows(h).length, 0);
  assert.match(h.root.textContent, /does not establish that the directory is empty/);
  h.browser.navigate("alice");
  data.storage.roots[0].directories[0].directories = [directory("pruned/retained", 40)];
  h.refresh([data]);
  clickRow(h, "pruned");
  assert.deepEqual(rowNames(h), ["retained/"]);
  assert.match(h.root.textContent, /Additional directories are not retained/);
  assert.doesNotMatch(rowNames(h).join(" "), /files|other/i);
});

test("shared freshness uses its own index date, not home status or report publication", () => {
  const data = user("alice", 100, {}, { stale: true, lastSeenAt: "2026-10-24T12:00:00Z" });
  data.storage.roots.unshift({ label: "home", scanner: "duc", state: "unavailable", path: "/home/alice", indexedAt: "2026-10-01T00:00:00Z" });
  const h = harness([data]);
  h.mount();
  assert.match(rows(h)[0].textContent, /Fresh index/);
  assert.equal(rows(h)[0].querySelector("time").dateTime, "2026-10-24T11:00:00.000Z");
  assert.doesNotMatch(rows(h)[0].textContent, /2026-10-01|Stale index/);
  data.storage.roots[1].indexedAt = "2026-10-23T00:00:00Z";
  h.refresh([data]);
  assert.match(rows(h)[0].textContent, /Stale index; needs refresh/);
  data.storage.roots[1].indexedAt = RECENT;
  data.lastSeenAt = "2026-10-23T00:00:00Z";
  h.refresh([data]);
  assert.match(rows(h)[0].textContent, /Stale index; needs refresh/);
});

test("legacy shared freshness does not inherit the Duc home's fourteen-hour threshold", () => {
  const data = user("alice", 100, { scanner: undefined, indexedAt: undefined });
  data.storage.observedAt = "2026-10-24T11:00:00Z";
  data.storage.roots.unshift({ label: "home", scanner: "duc", state: "ok", indexedAt: RECENT });
  const h = harness([data]);
  h.mount();
  assert.match(rows(h)[0].textContent, /Stale index/);
  assert.equal(rows(h)[0].querySelector("time").dateTime, "2026-10-24T11:00:00.000Z");
});

test("scan activity stays separate from cached sizes, including unknown work and an expired heartbeat", () => {
  const progress = { state: "indexing", startedAt: "2026-10-24T11:59:00Z", updatedAt: "2026-10-24T12:00:00Z", files: 0, allocatedBytes: 999999 };
  const data = user("alice", 10, { indexProgress: progress });
  const h = harness([data]);
  h.mount();
  assert.equal(rows(h)[0].children[1].textContent, "10 B");
  assert.match(rows(h)[0].textContent, /0 files processed/);
  assert.match(rows(h)[0].textContent, /no percentage or ETA/);
  assert.equal(rows(h)[0].querySelector("time").dateTime, "2026-10-24T11:00:00.000Z");
  delete progress.files;
  delete progress.allocatedBytes;
  progress.updatedAt = "2026-10-24T11:59:29.999Z";
  h.refresh([data]);
  assert.match(rows(h)[0].textContent, /heartbeat expired/);
  assert.doesNotMatch(rows(h)[0].textContent, /0 files processed|counted during this attempt/);
  data.storage.roots[0].state = "unavailable";
  data.storage.roots[0].complete = false;
  progress.updatedAt = "2026-10-24T12:00:00Z";
  progress.allocatedBytes = 999999;
  h.refresh([data]);
  assert.equal(rows(h)[0].children[1].textContent, "Unknown");
  assert.equal(rows(h)[0].querySelector(".storage-browser-bar").hidden, true);
});

test("row, breadcrumb and show-all focus survives replacement and falls back when its control disappears", () => {
  const users = Array.from({ length: 10 }, (_, i) => user(`person-${i}`, i + 1));
  const h = harness(users);
  h.mount();
  let toggle = h.root.querySelector(".storage-browser-controls").querySelector("button");
  toggle.click();
  assert.equal(h.document.activeElement.textContent, "Show largest 8 directories");
  h.refresh([...users].reverse());
  assert.equal(h.document.activeElement.textContent, "Show largest 8 directories");
  const target = rows(h).find((row) => row.querySelector("button").textContent === "person-2/").querySelector("button");
  target.focus();
  h.refresh([...users].reverse());
  assert.equal(h.document.activeElement.textContent, "person-2/");
  h.browser.navigate("person-2");
  currentCrumb(h).focus();
  h.refresh(users);
  assert.equal(h.document.activeElement, currentCrumb(h));
  h.browser.navigate();
  rows(h)[0].querySelector("button").focus();
  h.refresh(users.filter((entry) => entry.username !== "person-9"));
  assert.equal(h.document.activeElement, currentCrumb(h));
  toggle = h.root.querySelector(".storage-browser-controls").querySelector("button");
  toggle.focus();
  h.refresh(users.slice(0, 2));
  assert.equal(h.document.activeElement, currentCrumb(h));
});

test("open indexing progress and its summary focus survive a heartbeat before a queued toggle event", () => {
  const progress = { state: "indexing", startedAt: new Date(NOW - 60000).toISOString(), updatedAt: new Date(NOW).toISOString(), files: 12 };
  const data = user("alice", 100, { indexProgress: progress });
  const h = harness([data]);
  h.mount();
  const original = h.root.querySelector(".storage-browser-progress");
  original.open = true;
  original.querySelector("summary").focus();
  progress.files = 24;
  h.refresh([structuredClone(data)]);
  const replacement = h.root.querySelector(".storage-browser-progress");
  assert.notEqual(replacement, original);
  assert.equal(replacement.open, true);
  assert.equal(h.document.activeElement, replacement.querySelector("summary"));
  assert.match(replacement.textContent, /24 files processed/);
  assert.ok(replacement.querySelectorAll("span").some((item) => item.dataset.indexElapsedStart === progress.startedAt));
  assert.ok(replacement.querySelectorAll("time").every((item) => item.dateTime && item.title));
});

test("focus can be restored after the parent detaches the old root before render", () => {
  const h = harness([user("alice", 10)]);
  h.mount();
  rows(h)[0].querySelector("button").focus();
  h.container.replaceChildren();
  h.refresh();
  assert.equal(h.document.activeElement.textContent, "alice/");
});

test("directory names and paths containing markup, quotes and backslashes remain text and stable focus keys", () => {
  const name = '<img src=x onerror="evil()">\\quoted';
  const data = user("alice", 100, { directories: [directory(name, 80)] });
  const h = harness([data]);
  h.mount();
  h.browser.navigate("alice");
  assert.equal(rows(h)[0].querySelector("button").textContent, `${name}/`);
  assert.equal(h.root.querySelectorAll("img").length, 0);
  clickRow(h, name);
  assert.equal(currentCrumb(h).textContent, name);
  h.refresh([data]);
  assert.equal(h.document.activeElement, currentCrumb(h));
  up(h);
  assert.equal(h.document.activeElement.textContent, `${name}/`);
});

test("mobile disclosure and focus survive refresh before queued open and close toggles", () => {
  const progress = { state: "indexing", updatedAt: new Date(NOW).toISOString(), files: 12 };
  const data = user("alice", 100, { indexProgress: progress });
  const h = harness([data], "", { mobile: true });
  h.mount();
  const original = mobileRow(h, "alice");
  original.open = true;
  original.querySelector("summary").focus();
  progress.files = 24;
  h.refresh([structuredClone(data)]);
  let replacement = mobileRow(h, "alice");
  assert.equal(replacement.open, true);
  assert.equal(h.document.activeElement, replacement.querySelector("summary"));
  assert.match(replacement.querySelector(".storage-browser-mobile-details").textContent, /24 files processed/);
  replacement.querySelector("button").focus();
  h.refresh();
  replacement = mobileRow(h, "alice");
  assert.equal(h.document.activeElement, replacement.querySelector("button"));
  replacement.open = false;
  replacement.querySelector("summary").focus();
  h.refresh();
  assert.equal(mobileRow(h, "alice").open, false);
  assert.equal(h.document.activeElement, mobileRow(h, "alice").querySelector("summary"));
  original.dispatch("toggle"); // A late event from a detached, still-open node.
  h.browser.navigate("alice");
  up(h);
  assert.equal(mobileRow(h, "alice").open, false);
});

test("mobile Open directory, Up, refresh and viewport changes restore visible controls", () => {
  const data = user("alice", 100, { directories: [directory("cache", 50)] });
  const h = harness([data], "", { mobile: true });
  h.mount();
  mobileRow(h, "alice").open = true;
  mobileRow(h, "alice").querySelector("button").click();
  assert.equal(currentCrumb(h).textContent, "alice");
  const selected = h.root.querySelector(".storage-browser-mobile-selected").querySelector("details");
  selected.open = true;
  selected.querySelector("summary").focus();
  h.refresh();
  assert.equal(h.root.querySelector(".storage-browser-mobile-selected").querySelector("details").open, true);
  assert.equal(h.document.activeElement, h.root.querySelector(".storage-browser-mobile-selected").querySelector("summary"));
  mobileRow(h, "cache").open = true;
  mobileRow(h, "cache").querySelector("button").click();
  assert.equal(currentCrumb(h).textContent, "cache");
  up(h);
  assert.equal(h.document.activeElement, mobileRow(h, "cache").querySelector("summary"));
  h.setMobile(false);
  h.refresh();
  assert.equal(h.document.activeElement, rows(h)[0].querySelector("button"));
  h.setMobile(true);
  h.refresh();
  assert.equal(h.document.activeElement, mobileRow(h, "cache").querySelector("summary"));
  data.storage.roots[0].directories = [];
  h.refresh([data]);
  assert.equal(h.document.activeElement, currentCrumb(h));
  h.searchInput.focus();
  h.refresh();
  assert.equal(h.document.activeElement, h.searchInput);
});

test("mobile sizes retain independent null and zero measurements, exact bytes and allocated bars", () => {
  const users = [user("allocated-unknown", null, { apparentBytes: 0 }),
    user("apparent-unknown", 0, { apparentBytes: null, state: "partial", complete: false })];
  const h = harness(users, "", { mobile: true });
  h.mount();
  const unknown = mobileRow(h, "allocated-unknown");
  const zero = mobileRow(h, "apparent-unknown");
  assert.equal(unknown.querySelector(".storage-browser-mobile-size").textContent, "Unknown allocated");
  assert.match(unknown.querySelector("summary").textContent, /Allocated unknown/);
  assert.equal(unknown.querySelector(".storage-browser-bar").hidden, true);
  assert.deepEqual(unknown.querySelectorAll("dd").map((item) => item.textContent), ["Unknown", "Unknown", "0 B", "0"]);
  assert.equal(zero.querySelector(".storage-browser-mobile-size").textContent, "≥ 0 B allocated");
  assert.match(zero.querySelector("summary").textContent, /Apparent unknown.*lower bounds/);
  assert.equal(zero.querySelector(".storage-browser-bar").hidden, false);
  assert.deepEqual(zero.querySelectorAll("dd").map((item) => item.textContent), ["≥ 0 B", "≥ 0", "Unknown", "Unknown"]);
  const keys = h.root.querySelectorAll("[data-storage-browser-focus]").map((item) => item.dataset.storageBrowserFocus);
  assert.equal(new Set(keys).size, keys.length);
  const larger = user("large", 100, { directories: [directory("cache", 25, [], { apparentBytes: null })] });
  h.refresh([larger, user("small", 25)]);
  assert.equal(mobileRow(h, "small").querySelector(".storage-browser-bar-fill").style.width, "25%");
  assert.match(h.root.textContent, /largest matching user directory in this view \(100 B\)/);
  h.browser.navigate("large");
  assert.match(mobileRow(h, "cache").querySelector("summary").textContent, /Apparent unknown/);
  assert.deepEqual(mobileRow(h, "cache").querySelectorAll("dd").map((item) => item.textContent), ["25 B", "25", "Unknown", "Unknown"]);
});

test("mobile collapsed summaries expose index exceptions and activity without healthy repetition", () => {
  const users = [user("healthy", 100), user("stale", 80, { indexedAt: "2026-10-22T00:00:00Z" }),
    user("partial", 50, { state: "partial", complete: false, childrenTruncated: true }),
    user("scanning", 30, { indexProgress: { state: "indexing", updatedAt: new Date(NOW).toISOString(), allocatedBytes: 999999 } }),
    user("stopped", 20, { state: "partial", complete: false, scanLimit: "time_limit" })];
  const h = harness(users, "", { mobile: true });
  h.mount();
  assert.ok(mobileRows(h).every((row) => !row.open));
  assert.doesNotMatch(mobileRow(h, "healthy").querySelector("summary").textContent, /Fresh|Complete|index/);
  assert.match(mobileRow(h, "stale").querySelector("summary").textContent, /Stale index/);
  assert.match(mobileRow(h, "partial").querySelector("summary").textContent, /≥ 50 B.*Partial index.*lower bounds/);
  assert.match(mobileRow(h, "partial").querySelector("summary").textContent, /Some subdirectories are not retained/);
  assert.match(mobileRow(h, "scanning").querySelector("summary").textContent, /30 B.*Indexing directory metadata/);
  assert.doesNotMatch(mobileRow(h, "scanning").querySelector("summary").textContent, /999,999|976/);
  assert.match(mobileRow(h, "stopped").querySelector("summary").textContent, /Unknown.*Index unavailable.*Scan time limit reached/);
  assert.equal(mobileRow(h, "healthy").querySelector("time").dateTime, "2026-10-24T11:00:00.000Z");
  mobileRow(h, "stopped").querySelector("button").click();
  assert.equal(mobileRows(h).length, 0);
  assert.match(h.root.querySelector(".storage-browser-mobile-selected").querySelector("summary").textContent, /Index unavailable.*Scan time limit reached/);
});
