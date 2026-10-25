"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");
const { view } = require("./static/assets/notices.js");
const source = fs.readFileSync(path.join(__dirname, "static/assets/notices.js"), "utf8");
const now = Date.parse("2026-10-24T12:00:00Z");
const id = "2113838156193894447";
function fixture() {
  return { schemaVersion: 1, status: "ok", lastFetchedAt: "2026-10-24T11:59:00Z", notices: [{
    id, summary: "A Codex quota reset is planned.", timing: "Before 18:00 UTC today", audience: "Pro accounts",
    publishedAt: "2026-10-24T10:00:00Z", expiresAt: "2026-10-24T18:00:00Z",
    sources: [{ id, url: `https://xxcancel.com/thsottiaux/status/${id}`, quote: "Codex quotas will reset today." }],
  }] };
}
test("upcoming announcement preserves audience and exact XXCancel sources", () => {
  const result = view(fixture(), now);
  assert.equal(result.notices.length, 1);
  assert.equal(result.delayed, false);
  assert.equal(result.notices[0].audience, "Pro accounts");
  assert.equal(result.notices[0].sources[0].url, `https://xxcancel.com/thsottiaux/status/${id}`);
});
test("announcements expire without another successful request", () => {
  assert.equal(view(fixture(), Date.parse("2026-10-24T18:00:00Z")).notices.length, 0);
  const data = fixture();
  data.notices[0].resetAt = "2026-10-24T12:00:00Z";
  assert.equal(view(data, now).notices.length, 0);
});
test("missing or disabled optional feed adds no empty notification", () => {
  assert.deepEqual(view(null, now), { notices: [], delayed: false });
  assert.deepEqual(view({ status: "disabled", schemaVersion: 1 }, now), { notices: [], delayed: false });
});
test("stale and unavailable checks retain valid notices with a delayed label", () => {
  for (const change of [{ status: "unavailable" }, { stale: true }, { lastFetchedAt: "2026-10-24T08:00:00Z" }]) {
    const result = view({ ...fixture(), ...change }, now);
    assert.equal(result.delayed, true);
    assert.equal(result.notices.length, 1);
  }
});
test("noncanonical sources, unsupported times, and malformed announcements cannot produce a banner", () => {
  const changes = [
    { expiresAt: "2026-10-24T10:00:00Z" }, { expiresAt: "2026-10-28T10:00:00Z" },
    { publishedAt: "2026-10-25T00:00:00Z" }, { timing: "" }, { audience: "" }, { id: "" },
    { sources: [{ id, quote: "text", url: `https://xcancel.com/thsottiaux/status/${id}` }] },
    { sources: [{ id, quote: "text", url: "javascript:alert(1)" }] },
  ];
  for (const change of changes) {
    const data = fixture();
    Object.assign(data.notices[0], change);
    assert.equal(view(data, now).notices.length, 0, JSON.stringify(change));
  }
});
test("independent notice IDs link to a validated primary source", () => {
  const data = fixture();
  data.notices[0].id = "codex-pro-reset-2026-10-24";
  const result = view(data, now);
  assert.equal(result.notices.length, 1);
  assert.equal(result.notices[0].url, `https://xxcancel.com/thsottiaux/status/${id}`);
});
test("malformed optional entries are ignored without breaking live expiry", () => {
  const data = fixture();
  data.notices.unshift(null, "invalid");
  data.notices[2].sources.unshift(null);
  assert.equal(view(data, now).notices.length, 1);
  assert.deepEqual(view({ ...data, status: "unexpected" }, now), { notices: [], delayed: false });
});

// A small DOM harness exercises refresh, removal and focus.
class Element {
  constructor(tag, document) {
    this.tagName = tag.toUpperCase();
    this.ownerDocument = document;
    this.children = [];
    this.parentNode = null;
    this.dataset = {};
    this.className = "";
    this.hidden = false;
    this.text = "";
  }
  set textContent(value) { this.replaceChildren(); this.text = String(value); }
  get textContent() { return this.text + this.children.map((child) => child.textContent).join(""); }
  append(...children) {
    children.forEach((child) => {
      child.parentNode = this;
      this.children.push(child);
    });
  }
  replaceChildren(...children) {
    if (this.children.some((child) => child.contains(this.ownerDocument.activeElement))) {
      this.ownerDocument.activeElement = this.ownerDocument.body;
    }
    this.children.forEach((child) => { child.parentNode = null; });
    this.children = [];
    this.text = "";
    this.append(...children);
  }
  contains(node) { return this === node || this.children.some((child) => child.contains(node)); }
  matches(selector) {
    if (selector === "details[data-notice-id]") return this.tagName === "DETAILS" && this.dataset.noticeId !== undefined;
    if (selector === "[data-notice-focus]") return this.dataset.noticeFocus !== undefined;
    if (selector.startsWith(".")) return this.className.split(/\s+/).includes(selector.slice(1));
    return this.tagName === selector.toUpperCase();
  }
  querySelectorAll(selector) {
    return this.children.flatMap((child) => [...(child.matches(selector) ? [child] : []), ...child.querySelectorAll(selector)]);
  }
  querySelector(selector) { return this.querySelectorAll(selector)[0] || null; }
  focus() { this.ownerDocument.activeElement = this; }
}

async function harness(initial) {
  const document = { hidden: false, addEventListener() {} };
  document.createElement = (tag) => new Element(tag, document);
  document.createTextNode = (text) => {
    const node = document.createElement("#text");
    node.textContent = text;
    return node;
  };
  document.body = document.createElement("body");
  document.activeElement = document.body;
  const root = document.createElement("section");
  const selectedTab = document.createElement("button");
  document.body.append(root, selectedTab);
  document.querySelector = (selector) => selector === '.dashboard-tab[aria-selected="true"]' ? selectedTab : null;
  const intervals = new Map();
  const responses = [initial];
  class Clock extends Date { static now() { return now; } }
  const context = vm.createContext({
    document, Date: Clock, AbortController,
    setTimeout() { return 1; }, clearTimeout() {},
    setInterval(callback, delay) { intervals.set(delay, callback); },
    async fetch() {
      assert.ok(responses.length, "a response is queued for every refresh");
      const result = responses.shift();
      if (result instanceof Error) throw result;
      return { ok: true, status: 200, async json() { return result; } };
    },
  });
  context.window = context;
  vm.runInContext(source, context);
  context.ResetNotices.start(root);
  await new Promise(setImmediate);
  return {
    root, document, selectedTab,
    async refresh(result) {
      responses.push(result);
      await intervals.get(30000)();
    },
  };
}

for (const stale of [false, true]) {
  test(`pending empty snapshots withdraw prior cards and links with stale=${stale}, then recover`, async () => {
    const h = await harness(fixture());
    assert.equal(h.root.querySelectorAll("article").length, 1);
    assert.equal(h.root.querySelectorAll("a").length, 2);
    h.root.querySelector(".reset-notice-source").focus();

    await h.refresh({ ...fixture(), status: "pending", pendingPosts: 2, notices: [], stale });
    assert.equal(h.root.querySelectorAll("article").length, 0);
    assert.equal(h.root.querySelectorAll("a").length, 0);
    assert.equal(h.root.querySelectorAll(".reset-notice-health").length, stale ? 1 : 0);
    assert.equal(h.root.hidden, !stale);
    assert.equal(h.document.activeElement, stale ? h.root : h.selectedTab);

    await h.refresh({ ...fixture(), notices: [], stale: false });
    assert.equal(h.root.children.length, 0);
    assert.equal(h.root.hidden, true);
    assert.equal(h.document.activeElement, h.selectedTab);

    await h.refresh(new Error("network failed after withdrawal"));
    assert.equal(h.root.querySelectorAll("article").length, 0);
    assert.equal(h.root.querySelectorAll("a").length, 0);
  });
}

test("network and malformed responses retain the currently accepted notices", async () => {
  const h = await harness(fixture());
  h.root.querySelector(".reset-notice-source").focus();
  for (const response of [
    new Error("network failed"), null, { ...fixture(), schemaVersion: 2 },
    { ...fixture(), notices: null },
  ]) {
    await h.refresh(response);
    assert.equal(h.root.querySelectorAll("article").length, 1);
    assert.equal(h.root.querySelectorAll("a").length, 2);
    assert.equal(h.root.querySelectorAll(".reset-notice-health").length, 1);
    assert.equal(h.document.activeElement, h.root.querySelector(".reset-notice-source"));
  }
  await h.refresh({ ...fixture(), status: "pending", pendingPosts: 1, notices: [], stale: true });
  assert.equal(h.root.querySelectorAll("a").length, 0);
  assert.equal(h.document.activeElement, h.root);
});
