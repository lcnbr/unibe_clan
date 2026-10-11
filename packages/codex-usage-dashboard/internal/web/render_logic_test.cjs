"use strict";

const assert = require("node:assert/strict");
const test = require("node:test");
const logic = require("./static/assets/render_logic.js");

function fakeClock() {
  let time = 0;
  let nextID = 0;
  const timers = new Map();
  return {
    now: () => time,
    setTimer(callback, delay) { const id = ++nextID; timers.set(id, { at: time + delay, callback }); return id; },
    clearTimer(id) { timers.delete(id); },
    advance(ms) {
      const target = time + ms;
      while (true) {
        const due = Array.from(timers.entries()).filter(([, timer]) => timer.at <= target).sort((a, b) => a[1].at - b[1].at)[0];
        if (!due) break;
        time = due[1].at;
        timers.delete(due[0]);
        due[1].callback();
      }
      time = target;
    },
    pending: () => timers.size,
  };
}

test("bursts render at most once per second and the trailing render uses the latest state", () => {
  const clock = fakeClock();
  const renders = [];
  let state = 0;
  const scheduler = logic.createScheduler({ ...clock, render: () => renders.push([clock.now(), state]), isActive: () => true });
  scheduler.request();
  for (let index = 1; index <= 30; index++) {
    state = index;
    scheduler.request();
    clock.advance(10);
  }
  assert.deepEqual(renders, [[0, 0]]);
  assert.equal(clock.pending(), 1);
  clock.advance(700);
  assert.deepEqual(renders, [[0, 0], [1000, 30]]);
  clock.advance(1000);
  assert.equal(renders.length, 2);
});

test("sustained live updates are coalesced without postponing indefinitely", () => {
  const clock = fakeClock();
  const renders = [];
  const scheduler = logic.createScheduler({ ...clock, render: () => renders.push(clock.now()), isActive: () => true });
  for (let index = 0; index < 30; index++) { scheduler.request(); clock.advance(400); }
  assert.ok(renders.length <= 13);
  assert.ok(renders.length >= 12);
  renders.slice(1).forEach((at, index) => assert.ok(at - renders[index] >= 1000));
});

test("hidden or other-tab state never renders and returns directly to the latest state", () => {
  for (const inactiveReason of ["hidden", "storage"]) {
    const clock = fakeClock();
    let active = true;
    let state = 1;
    const rendered = [];
    const scheduler = logic.createScheduler({ ...clock, render: () => rendered.push(state), isActive: () => active });
    scheduler.request();
    state = 2;
    scheduler.request();
    active = false;
    scheduler.visibilityChanged();
    assert.equal(clock.pending(), 0, inactiveReason);
    for (let index = 3; index <= 100; index++) { state = index; scheduler.request(); clock.advance(100); }
    assert.deepEqual(rendered, [1], inactiveReason);
    assert.equal(clock.pending(), 0, inactiveReason);
    active = true;
    scheduler.visibilityChanged();
    assert.deepEqual(rendered, [1, 100], inactiveReason);
    scheduler.visibilityChanged();
    assert.deepEqual(rendered, [1, 100], inactiveReason);
  }
});

test("return within the throttle interval still respects the one-second limit", () => {
  const clock = fakeClock();
  let active = true;
  let count = 0;
  const scheduler = logic.createScheduler({ ...clock, render: () => count++, isActive: () => active });
  scheduler.request();
  active = false;
  scheduler.visibilityChanged();
  scheduler.request();
  clock.advance(200);
  active = true;
  scheduler.visibilityChanged();
  assert.equal(count, 1);
  clock.advance(800);
  assert.equal(count, 2);
});

test("a delayed timer cannot render after the view becomes inactive", () => {
  const clock = fakeClock();
  let active = true;
  let count = 0;
  const scheduler = logic.createScheduler({ ...clock, render: () => count++, isActive: () => active });
  scheduler.request();
  scheduler.request();
  active = false;
  clock.advance(1000);
  assert.equal(count, 1);
  active = true;
  scheduler.visibilityChanged();
  assert.equal(count, 2);
});

function account() {
  return { accountKey: "one", account: { email: "one@example.com", planType: "pro" }, state: "ok", stale: false,
    observedAt: "2026-10-11T12:00:00Z", lastSeenAt: "2026-10-11T12:00:00Z", lifetimeTokens: 100,
    mainUsage: { usedPercent: 20, remainingPercent: 80, windowDurationMins: 10080, resetsAt: 1792000000 },
    usageCredits: { hasCredits: true, unlimited: false, balance: "12.5" }, resetCreditsAvailable: 2,
    users: [{ username: "alice", role: "consumer", state: "ok", stale: false, activeChatsKnown: true,
      codexVersion: "0.161.0", codexVersionObservedAt: "2026-10-11T12:00:00Z", lastSeenAt: "2026-10-11T12:00:00Z" }],
    activeChats: [{ username: "alice", taskName: "Build", running: true, updatedAt: "2026-10-11T12:00:00Z" }] };
}
const options = { activeResets: { one: { windowStartedAt: 1791395200, resetsAt: 1792000000 } }, floatingWindows: { one: false } };
const copy = (value) => JSON.parse(JSON.stringify(value));

test("transport and freshness timestamps do not invalidate either table", () => {
  const before = account();
  const after = copy(before);
  after.observedAt = after.lastSeenAt = "2026-10-11T12:01:00Z";
  after.users[0].lastSeenAt = after.users[0].codexVersionObservedAt = "2026-10-11T12:01:00Z";
  after.activeChats[0].updatedAt = "2026-10-11T12:01:00Z";
  assert.equal(logic.accountTableSignature([before], options), logic.accountTableSignature([after], options));
  assert.equal(logic.userMappingSignature([before], [], options), logic.userMappingSignature([after], [], options));
});

test("observed-column sorting opts into freshness invalidation", () => {
  const before = account();
  const after = copy(before);
  after.observedAt = after.users[0].lastSeenAt = "2026-10-11T12:01:00Z";
  assert.notEqual(logic.accountTableSignature([before], { ...options, observedSort: true }), logic.accountTableSignature([after], { ...options, observedSort: true }));
  assert.notEqual(logic.userMappingSignature([before], [], { observedSort: true }), logic.userMappingSignature([after], [], { observedSort: true }));
});

test("quota/credits/token changes affect the account table but not the user mapping or timeline", () => {
  const before = account();
  for (const mutate of [
    (value) => value.mainUsage.usedPercent++, (value) => value.mainUsage.remainingPercent--,
    (value) => value.usageCredits.balance = "9", (value) => value.resetCreditsAvailable++, (value) => value.lifetimeTokens++,
  ]) {
    const after = copy(before);
    mutate(after);
    assert.notEqual(logic.accountTableSignature([before], options), logic.accountTableSignature([after], options));
    assert.equal(logic.userMappingSignature([before], [], options), logic.userMappingSignature([after], [], options));
    assert.equal(logic.timelineSignature([before], options), logic.timelineSignature([after], options));
  }
});

test("version changes invalidate mapping only; mapping/chat/status changes retain their displayed fields", () => {
  const before = account();
  const after = copy(before);
  after.users[0].codexVersion = "0.162.0";
  assert.equal(logic.accountTableSignature([before], options), logic.accountTableSignature([after], options));
  assert.notEqual(logic.userMappingSignature([before], [], options), logic.userMappingSignature([after], [], options));
  for (const mutate of [(value) => value.users[0].stale = true, (value) => value.activeChats[0].taskName = "Test", (value) => value.account.email = "new@example.com"]) {
    const changed = copy(before); mutate(changed);
    assert.notEqual(logic.accountTableSignature([before], options), logic.accountTableSignature([changed], options));
    assert.notEqual(logic.userMappingSignature([before], [], options), logic.userMappingSignature([changed], [], options));
  }
});

test("timeline invalidates only on reset geometry, history, ordering, filter, day, or viewport changes", () => {
  const before = [account()];
  const initial = { ...options, historyVersion: 1, width: 900, smallViewport: false, localOnly: false, day: 1000 };
  const signature = logic.timelineSignature(before, initial);
  for (const changed of [
    { historyVersion: 2 }, { width: 901 }, { smallViewport: true }, { localOnly: true }, { day: 2000 },
    { activeResets: { one: { windowStartedAt: 1, resetsAt: 2 } } }, { floatingWindows: { one: true } },
  ]) assert.notEqual(signature, logic.timelineSignature(before, { ...initial, ...changed }));
  const second = { ...account(), accountKey: "two" };
  assert.notEqual(logic.timelineSignature([...before, second], initial), logic.timelineSignature([second, ...before], initial));
});

test("history transport revision and active usage refreshes do not reconstruct history", () => {
  const history = { revision: 1, generatedAt: "now", trackingSince: "start", retentionDays: 366,
    accounts: [{ accountKey: "one", active: { windowStartedAt: 1, resetsAt: 2, usedPercent: 20 }, events: [], adjustments: [], resetPoints: [] }] };
  const changed = copy(history);
  changed.revision = 2;
  changed.generatedAt = "later";
  changed.accounts[0].active.usedPercent = 21;
  assert.equal(logic.historySignature(history), logic.historySignature(changed));
  changed.accounts[0].events.push({ windowStartedAt: 1, resetsAt: 2, usedPercentBefore: 90 });
  assert.notEqual(logic.historySignature(history), logic.historySignature(changed));
  assert.notEqual(logic.historySignature(history), logic.historySignature({ ...history, degraded: true }));
});

test("unchanged storage/cleanup snapshot timestamps do not invalidate the directory tree", () => {
  const before = { schemaVersion: 1, generatedAt: "now", revision: 1, users: [{ username: "alice", usedBytes: 4 }] };
  assert.equal(logic.storageSignature(before), logic.storageSignature({ ...before, generatedAt: "later", revision: 2 }));
  assert.notEqual(logic.storageSignature(before), logic.storageSignature({ ...before, users: [{ username: "alice", usedBytes: 5 }] }));
});
