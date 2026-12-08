import test from 'node:test'
import assert from 'node:assert/strict'
import { createSourceUpdates, sourceKey, sourceUpdateLabel } from '../src/sourceUpdates.ts'

const origin = { type: 'github', repository: 'owner/repo', ref: 'main', commit: 'a'.repeat(40) }
const fixture = now => ({ origin, checkedAt: new Date(now).toISOString(), attemptedAt: new Date(now).toISOString(), retryAfter: new Date(now + 60000).toISOString(), nextCheckAt: new Date(now + 21600000).toISOString(), noRelease: true, candidates: [{ kind: 'ref', ref: 'main', commit: 'b'.repeat(40), comparison: 'ahead', aheadBy: 2, behindBy: 0 }] })
const memory = () => { const m = new Map(); return { getItem: key => m.get(key), setItem: (key, value) => m.set(key, value) } }

test('upstream checks share requests and survive refresh without repeated polling', async () => {
  let time = Date.now(), calls = 0, complete
  const storage = memory(), request = () => { calls++; return new Promise(resolve => { complete = resolve }) }
  const cache = createSourceUpdates({ storage, now: () => time, request })
  const first = cache.refresh(origin), second = cache.refresh({ ...origin }, true)
  assert.equal(first, second)
  complete(fixture(time)); await first
  await cache.refresh(origin); await cache.refresh(origin, true)
  assert.equal(calls, 1)
  const restored = createSourceUpdates({ storage, now: () => time, request })
  assert.equal(sourceUpdateLabel(restored.results.value[sourceKey(origin)]), '上游有更新')
  await restored.refresh(origin); assert.equal(calls, 1)
  time += 21600001
  const next = restored.refresh(origin); complete(fixture(time)); await next
  assert.equal(calls, 2)
})

test('failures retain the previous result, back off, and cannot report latest', async () => {
  let time = Date.now(), calls = 0, fail = false
  const cache = createSourceUpdates({ storage: memory(), now: () => time, request: () => { calls++; if (fail) throw new Error('offline'); return Promise.resolve(fixture(time)) } })
  await cache.refresh(origin); const checked = cache.results.value[sourceKey(origin)].checkedAt
  time += 60001; fail = true; await cache.refresh(origin, true)
  assert.equal(cache.results.value[sourceKey(origin)].checkedAt, checked)
  assert.equal(sourceUpdateLabel(cache.results.value[sourceKey(origin)]), '上游有更新（缓存）')
  assert.equal(cache.checking.value[sourceKey(origin)], undefined)
  await cache.refresh(origin, true); assert.equal(calls, 2)
})

test('switching or unmounting sources ignores late results and aborts only the final subscriber', async () => {
  let resolve, signal
  const cache = createSourceUpdates({ storage: memory(), request: (_origin, _force, abort) => { signal = abort; return new Promise(done => { resolve = done }) } })
  const one = cache.subscribe(origin), two = cache.subscribe(origin)
  const pending = cache.refresh(origin)
  one(); assert.equal(signal.aborted, false)
  two(); assert.equal(signal.aborted, true)
  resolve(fixture(Date.now())); await pending
  assert.equal(cache.results.value[sourceKey(origin)], undefined)
  assert.equal(cache.checking.value[sourceKey(origin)], undefined)
})

test('backend restart failure retains browser cache and mismatched origin is ignored', async () => {
  let time = Date.now(), mode = 'ok'
  const cache = createSourceUpdates({ storage: memory(), now: () => time, request: async () => {
    const value = fixture(time)
    if (mode === 'failed') return { ...value, checkedAt: undefined, candidates: [], error: 'network failed' }
    if (mode === 'wrong') return { ...value, origin: { ...origin, commit: 'f'.repeat(40) } }
    return value
  } })
  await cache.refresh(origin); const previous = cache.results.value[sourceKey(origin)].checkedAt
  mode = 'failed'; time += 60001; await cache.refresh(origin, true)
  assert.equal(cache.results.value[sourceKey(origin)].checkedAt, previous)
  assert.equal(cache.results.value[sourceKey(origin)].candidates.length, 1)
  mode = 'wrong'; time += 60001; await cache.refresh(origin, true)
  assert.equal(cache.results.value[sourceKey(origin)].origin.commit, origin.commit)
  assert.equal(cache.results.value[sourceKey(origin)].checkedAt, previous)
})

test('older releases and diverged history are not advertised as newer versions', () => {
  const value = fixture(Date.now())
  value.candidates[0].comparison = 'behind'
  assert.equal(sourceUpdateLabel(value), '上游无新提交')
  value.candidates[0].comparison = 'diverged'
  assert.equal(sourceUpdateLabel(value), '上游历史有分歧')
  value.candidates[0].error = 'unknown'
  assert.equal(sourceUpdateLabel(value), '上游暂未同步')
})
