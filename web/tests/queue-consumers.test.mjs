import test from 'node:test'
import assert from 'node:assert/strict'
import { queueConsumerDraft, queueConsumerConfiguration, queueConsumerMessageRisk, queueConsumerSourceConflict, queueConsumerSourceDraft } from '../src/queueConsumers.mjs'

const id = 'b'.repeat(32), deadId = 'c'.repeat(32)
const targets = { workers: [{ name: 'consumer' }], queues: [{ queue_id: id, queue_name: 'jobs' }, { queue_id: deadId, queue_name: 'dead' }] }
test('consumer configuration preserves absent, automatic, fixed and zero settings', () => {
  const draft = queueConsumerDraft(); draft.script = 'consumer'
  assert.deepEqual(queueConsumerConfiguration(draft, targets, id), { type: 'worker', script_name: 'consumer', settings: {} })
  draft.concurrency = 'automatic'; draft.settings.max_retries = 0; draft.settings.max_wait_time_ms = '0'
  assert.deepEqual(queueConsumerConfiguration(draft, targets, id).settings, { max_retries: 0, max_wait_time_ms: 0, max_concurrency: null })
  draft.concurrency = 'fixed'; draft.maxConcurrency = 250
  assert.equal(queueConsumerConfiguration(draft, targets, id).settings.max_concurrency, 250)
  draft.maxConcurrency = ''
  assert.throws(() => queueConsumerConfiguration(draft, targets, id))
  draft.type = 'http_pull'; draft.settings.visibility_timeout_ms = '0'
  const http = queueConsumerConfiguration(draft, targets, id)
  assert.deepEqual(http, { type: 'http_pull', settings: { max_retries: 0, visibility_timeout_ms: 0 } })
})
test('consumer drafts preserve selected dead-letter identity and reject invalid targets', () => {
  const consumer = { type: 'worker', script_name: 'consumer', dead_letter_queue: 'dead', settings: { max_concurrency: null, max_retries: 0 } }
  const draft = queueConsumerDraft(consumer, targets.queues)
  assert.equal(draft.deadLetterId, deadId)
  assert.equal(draft.concurrency, 'automatic')
  assert.deepEqual(queueConsumerConfiguration(draft, targets, id), consumer)
  draft.deadLetterId = id
  assert.throws(() => queueConsumerConfiguration(draft, targets, id))
  draft.deadLetterId = 'missing'
  assert.throws(() => queueConsumerConfiguration(draft, targets, id))
  draft.deadLetterId = ''; draft.script = 'missing'
  assert.throws(() => queueConsumerConfiguration(draft, targets, id))
  assert.throws(() => queueConsumerConfiguration(draft, undefined, id))
})
test('consumer limits and message loss are explicit for complete replacement', () => {
  const draft = queueConsumerDraft(); draft.script = 'consumer'
  for (const [key, value] of [['batch_size', 0], ['max_retries', 101], ['retry_delay', 86401], ['max_wait_time_ms', 60001], ['batch_size', 1.2], ['max_retries', ' ']]) {
    draft.settings[key] = value; assert.throws(() => queueConsumerConfiguration(draft, targets, id)); draft.settings[key] = ''
  }
  const previous = { dead_letter_queue: 'dead', settings: { max_retries: 10 } }
  assert.equal(queueConsumerMessageRisk({ settings: {} }), true)
  assert.equal(queueConsumerMessageRisk({ dead_letter_queue: 'dead', settings: { max_retries: 10 } }, previous), false)
  assert.equal(queueConsumerMessageRisk({ dead_letter_queue: 'dead', settings: { max_retries: 0 } }, previous), true)
  assert.equal(queueConsumerMessageRisk({ dead_letter_queue: 'dead', settings: {} }, previous), true)
  assert.equal(queueConsumerMessageRisk({ dead_letter_queue: 'other', settings: { max_retries: 10 } }, previous), true)
})

test('source consumers are explicit complete drafts and preserve nullable and zero settings', () => {
  const source = { queueName: 'jobs', deadLetterQueue: 'dead', settings: { max_concurrency: null, max_retries: 0, max_wait_time_ms: 0 } }
  const snapshot = { queue: targets.queues[0], items: [] }
  const before = JSON.stringify({ source, snapshot, targets })
  const loaded = queueConsumerSourceDraft(source, 'consumer', snapshot, targets)
  assert.equal(loaded.consumer, undefined)
  assert.equal(loaded.draft.deadLetterId, deadId)
  assert.deepEqual(queueConsumerConfiguration(loaded.draft, targets, id), { type: 'worker', script_name: 'consumer', dead_letter_queue: 'dead', settings: source.settings })
  assert.equal(JSON.stringify({ source, snapshot, targets }), before)
  const previous = { type: 'worker', script_name: 'consumer', editable: true, settings: { batch_size: 80, max_retries: 10 }, dead_letter_queue: 'dead' }
  const updated = queueConsumerSourceDraft(source, 'consumer', { ...snapshot, items: [previous] }, targets)
  assert.equal(updated.consumer, previous)
  assert.equal(updated.draft.settings.batch_size, '')
  assert.equal(queueConsumerMessageRisk(queueConsumerConfiguration(updated.draft, targets, id), previous), true)
  assert.equal(queueConsumerSourceDraft({ queueName: 'jobs', settings: {} }, 'consumer', snapshot, targets).draft.concurrency, 'default')
})

test('source consumer import refuses wrong account targets and destructive conflicts', () => {
  const source = { queueName: 'jobs', settings: {} }, snapshot = { queue: targets.queues[0], items: [] }
  for (const current of [undefined, { ...snapshot, queue: { ...snapshot.queue, queue_name: 'other' } },
    { ...snapshot, items: [{ type: 'http_pull' }] }, { ...snapshot, items: [{ type: 'worker', script_name: 'other', editable: true }] },
    { ...snapshot, items: [{ type: 'worker', script_name: 'consumer', editable: false }] }, { ...snapshot, items: [{}, {}] }]) {
    assert.ok(queueConsumerSourceConflict(source, 'consumer', current))
    assert.throws(() => queueConsumerSourceDraft(source, 'consumer', current, targets))
  }
  for (const currentTargets of [undefined, { ...targets, workers: [] }, { ...targets, queues: [] },
    { ...targets, queues: [{ ...targets.queues[0], queue_id: 'other' }] }, { ...targets, queues: [...targets.queues, targets.queues[0]] }]) {
    assert.throws(() => queueConsumerSourceDraft(source, 'consumer', snapshot, currentTargets))
  }
  for (const invalid of [{ ...source, deadLetterQueue: 'missing' }, { ...source, deadLetterQueue: 'jobs' },
    { ...source, settings: { visibility_timeout_ms: 0 } }, { ...source, settings: { future: true } }, { ...source, settings: { max_retries: 101 } }]) {
    assert.throws(() => queueConsumerSourceDraft(invalid, 'consumer', snapshot, targets))
  }
})
