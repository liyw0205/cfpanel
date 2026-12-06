import { test } from 'node:test';
import assert from 'node:assert/strict';
import { pollRestart } from '../src/restartPolling.ts';

const flush = async () => { for (let i = 0; i < 6; i++) await Promise.resolve(); };
function fixture(t, probe) {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const events = [];
  const stop = pollRestart({ probe, onReady: () => events.push('ready'), onTimeout: () => events.push('timeout'), onFailed: message => events.push(message) });
  return { events, stop };
}

test('a ready backend refreshes immediately and stops the timeout', async t => {
  const { events } = fixture(t, async () => ({ state: 'ready' }));
  await flush();
  assert.deepEqual(events, ['ready']);
  t.mock.timers.tick(10000); await flush();
  assert.deepEqual(events, ['ready']);
});

test('temporary restart failures retry and succeed without waiting ten seconds', async t => {
  let calls = 0;
  const { events } = fixture(t, async () => { if (++calls < 2) throw new Error('offline'); return { state: 'ready' }; });
  await flush(); t.mock.timers.tick(500); await flush();
  assert.equal(calls, 2);
  assert.deepEqual(events, ['ready']);
});

test('hard timeout aborts a stalled request and ignores a late success', async t => {
  let complete, signal, calls = 0;
  const { events } = fixture(t, current => { calls++; signal = current; return new Promise(resolve => { complete = resolve; }); });
  t.mock.timers.tick(10000); await flush();
  assert.equal(signal.aborted, true);
  assert.equal(calls, 1);
  assert.deepEqual(events, ['timeout']);
  complete({ state: 'ready' }); await flush();
  t.mock.timers.tick(10000); await flush();
  assert.deepEqual(events, ['timeout']);
});

test('attempts time out individually and never overlap', async t => {
  let calls = 0, active = 0, peak = 0;
  const { stop } = fixture(t, signal => {
    calls++; active++; peak = Math.max(peak, active);
    return new Promise((_, reject) => signal.addEventListener('abort', () => { active--; reject(new Error('aborted')); }, { once: true }));
  });
  t.mock.timers.tick(1500); await flush();
  t.mock.timers.tick(500); await flush();
  assert.equal(calls, 2); assert.equal(peak, 1);
  stop(); await flush(); assert.equal(active, 0);
});

test('leaving the update page cancels timers and prevents a late reload', async t => {
  let complete;
  const { events, stop } = fixture(t, () => new Promise(resolve => { complete = resolve; }));
  stop(); complete({ state: 'ready' }); await flush();
  t.mock.timers.tick(10000); await flush();
  assert.deepEqual(events, []);
});

test('a confirmed update failure stops polling and reports the real error', async t => {
  const { events } = fixture(t, async () => ({ state: 'failed', message: 'rolled back' }));
  await flush(); t.mock.timers.tick(10000); await flush();
  assert.deepEqual(events, ['rolled back']);
});
