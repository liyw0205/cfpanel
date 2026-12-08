import test from 'node:test'
import assert from 'node:assert/strict'
import { analyticsBuckets, analyticsCPU, analyticsErrorRate, invocationStatus } from '../src/workerAnalytics.ts'

test('analytics preserves missing buckets instead of inventing zero traffic', () => {
  const data = { start: '2026-12-09T10:30:00Z', end: '2026-12-09T12:30:00Z', bucketSeconds: 3600, series: [{ time: '2026-12-09T11:00:00Z', requests: 0, errors: 0 }] }
  const items = analyticsBuckets(data)
  assert.equal(items.length, 3)
  assert.equal(items[0].point, undefined)
  assert.equal(items[1].point.requests, 0)
  assert.equal(items[2].point, undefined)
  assert.equal(analyticsBuckets({ ...data, bucketSeconds: 0 }).length, 0)
})

test('analytics reports milliseconds and a missing denominator accurately', () => {
  assert.equal(analyticsCPU(0.25), '0.25 ms')
  assert.equal(analyticsErrorRate(0, 0), '无请求数据')
  assert.equal(analyticsErrorRate(100, 3), '3%')
  assert.equal(invocationStatus('clientDisconnected'), '客户端断开')
  assert.equal(invocationStatus('futureStatus'), 'futureStatus')
})
