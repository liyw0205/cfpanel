import test from 'node:test'
import assert from 'node:assert/strict'
import { queueConsumerDraft, queueConsumerConfiguration, queueConsumerMessageRisk } from '../src/queueConsumers.mjs'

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
