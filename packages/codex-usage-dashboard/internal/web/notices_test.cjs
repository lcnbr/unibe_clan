"use strict";
const test = require("node:test");
const assert = require("node:assert/strict");
const { view } = require("./static/assets/notices.js");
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
