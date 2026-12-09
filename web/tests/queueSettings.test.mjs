import { test } from 'node:test'
import assert from 'node:assert/strict'
import { queueSettingsDraft, queueSettingsPatch, queueRetentionRisk, queueDeleteReady } from '../src/queueSettings.mjs'

test('queue settings stage explicit changes, preserving omitted values, zero and false', () => {
  const queue = { settings: { delivery_delay: 0, delivery_paused: true, message_retention_period: 86400 } }
  const draft = queueSettingsDraft(queue)
  assert.deepEqual(queueSettingsPatch(queue, draft), {})
  assert.deepEqual(queueSettingsPatch(queue, { ...draft, delay: '', paused: 'resume' }), { delivery_paused: false })
  assert.deepEqual(queueSettingsPatch(undefined, { delay: 0, retention: '', paused: 'pause' }), { delivery_delay: 0 })
  assert.deepEqual(queueSettingsPatch(queue, { ...draft, delay: 1, retention: 60 }), { delivery_delay: 1, message_retention_period: 60 })
  for (const delay of [-1, 86401, 1.5, 'abc']) assert.throws(() => queueSettingsPatch(queue, { ...draft, delay }))
  for (const retention of [0, 59, 1209601, 1.5]) assert.throws(() => queueSettingsPatch(queue, { ...draft, retention }))
})

test('retention changes and deletion require positive evidence, not missing counts', () => {
  assert.equal(queueRetentionRisk({ settings: {} }, { message_retention_period: 60 }), true)
  assert.equal(queueRetentionRisk({ settings: { message_retention_period: 120 } }, { message_retention_period: 60 }), true)
  assert.equal(queueRetentionRisk({ settings: { message_retention_period: 60 } }, { message_retention_period: 120 }), false)
  assert.equal(queueRetentionRisk(undefined, { message_retention_period: 60 }), false)
  const preview = { scanComplete: true, blockers: [], references: [], fingerprint: 'a'.repeat(64) }
  assert.equal(queueDeleteReady(preview), true)
  for (const patch of [{ scanComplete: false }, { blockers: ['unknown history'] }, { references: [{}] }, { fingerprint: '' }]) assert.equal(queueDeleteReady({ ...preview, ...patch }), false)
  assert.equal(queueDeleteReady(), false)
})
