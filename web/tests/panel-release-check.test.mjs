import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createPanelReleaseCheck } from '../src/panelReleaseCheck.ts';

const scope = { instanceId: 'fixture', version: 'v0.12.2', channel: 'stable', intervalHours: 1 };
const storage = () => {
  const data = new Map();
  return { getItem: key => data.get(key) || null, setItem: (key, value) => data.set(key, value) };
};
function fixture(saved = storage()) {
  let time = Date.parse('2026-12-07T08:00:00Z'), calls = 0, fail = false, latest = 'v0.12.3', hold;
  const checks = createPanelReleaseCheck({ storage: saved, now: () => time, request: async version => {
    calls++;
    if (hold) await hold;
    if (fail) throw new Error('offline');
    return { status: { version: scope.version, instanceId: scope.instanceId }, info: { current: scope.version, latest: version || latest, target: 'linux-arm64', channel: scope.channel, available: latest !== scope.version, installable: latest !== scope.version, stale: false, checkedAt: new Date(time).toISOString() } };
  } });
  checks.configure(scope); checks.setEnabled(true);
  return { checks, saved, get calls() { return calls; }, advance: ms => { time += ms; }, fail: value => { fail = value; }, latest: value => { latest = value; }, hold: promise => { hold = promise; } };
}

test('automatic and manual checks share a request and respect the configured interval', async () => {
  const f = fixture();
  let release; f.hold(new Promise(resolve => { release = resolve; }));
  const automatic = f.checks.refresh(false, ''), manual = f.checks.refresh(true);
  assert.equal(f.calls, 1); release(); await automatic; await manual;
  assert.equal(f.checks.latest.value.latest, 'v0.12.3');
  assert.equal(f.checks.isVerified(), true);
  await f.checks.refresh(); assert.equal(f.calls, 1);
  f.advance(3600001); await f.checks.refresh(); assert.equal(f.calls, 2);
});

test('cached results survive refresh and selected versions remain separate from latest', async () => {
  const f = fixture(); await f.checks.refresh();
  f.checks.select('v0.13.0'); await f.checks.refresh();
  assert.equal(f.checks.info.value.latest, 'v0.13.0');
  assert.equal(f.checks.latest.value.latest, 'v0.12.3');
  const restored = fixture(f.saved);
  assert.equal(restored.checks.selection.value, 'v0.13.0');
  assert.equal(restored.checks.info.value.latest, 'v0.13.0');
  assert.equal(restored.checks.info.value.installable, false);
  assert.equal(restored.checks.isVerified(), false);
  await restored.checks.refresh(); assert.equal(restored.checks.isVerified(), true);
  for (const override of [{ instanceId: 'different' }, { version: 'v0.13.0' }, { channel: 'prerelease' }]) {
    restored.checks.configure({ ...scope, ...override });
    assert.equal(restored.checks.info.value, undefined);
    assert.equal(restored.checks.latest.value, undefined);
  }
});

test('failed rechecks retain results, disable installation and retry with backoff', async () => {
  const f = fixture(); await f.checks.refresh();
  f.fail(true); await f.checks.refresh(true);
  assert.equal(f.checks.info.value.latest, 'v0.12.3');
  assert.equal(f.checks.isVerified(), false);
  assert.equal(f.checks.error.value, 'offline');
  await f.checks.refresh(); assert.equal(f.calls, 2);
  f.advance(30000); await f.checks.refresh(); assert.equal(f.calls, 3);
  f.advance(30000); await f.checks.refresh(); assert.equal(f.calls, 3);
  f.fail(false); f.latest(scope.version); await f.checks.refresh(true);
  assert.equal(f.checks.latest.value.available, false);
  assert.equal(f.checks.error.value, '');
});

test('hidden or logged out pages stop requests and ignore late results', async () => {
  const f = fixture(); let release;
  f.hold(new Promise(resolve => { release = resolve; }));
  const request = f.checks.refresh();
  f.checks.setEnabled(false); release(); await request;
  assert.equal(f.checks.info.value, undefined);
  await f.checks.refresh(true); assert.equal(f.calls, 1);
  f.checks.setEnabled(true); await f.checks.refresh(); assert.equal(f.calls, 2);
  f.checks.configure(); f.checks.setEnabled(false);
  assert.equal(f.checks.info.value, undefined);
  await f.checks.refresh(true); assert.equal(f.calls, 2);
});

test('a changed instance or runtime version cannot validate an old candidate', async () => {
  const f = fixture(); await f.checks.refresh();
  f.checks.configure({ ...scope, instanceId: 'new-instance' });
  await f.checks.refresh();
  assert.equal(f.checks.info.value, undefined);
  assert.equal(f.checks.isVerified(), false);
  assert.match(f.checks.error.value, /程序版本或更新渠道已变化/);
});

test('unavailable browser storage does not prevent checking', async () => {
  const f = fixture({ getItem() { throw new Error('blocked'); }, setItem() { throw new Error('blocked'); } });
  await f.checks.refresh();
  assert.equal(f.checks.info.value.latest, 'v0.12.3');
  assert.equal(f.checks.isVerified(), true);
});
