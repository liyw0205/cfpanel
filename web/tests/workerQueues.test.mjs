import test from 'node:test'
import assert from 'node:assert/strict'
import { validWorkerQueueName, validWorkerQueueDelay, workerQueueRows, workerQueueChanges, workerQueueBuildDraft, workerQueueHistoryDraft } from '../src/workerQueues.mjs'
import { createWorkerHistoryDraft } from '../src/workerHistoryDraft.mjs'
import { workerSourceDraft } from '../src/workerSourceDraft.mjs'

test('producer delay survives source, history and explicit zero without changing the queue', () => {
  for (const delay of [0, 60, 86400]) {
    const rows = workerQueueRows([{ name: 'JOBS', type: 'queue', queueName: 'jobs', queueEditable: true, deliveryDelay: delay }])
    assert.equal(rows[0].deliveryDelay, delay)
    rows[0].action = 'set'; rows[0].queueId = 'b'.repeat(32)
    assert.equal(workerQueueChanges(rows)[0].deliveryDelay, delay)
    const draft = workerQueueBuildDraft([], [{ name: 'JOBS', queueName: 'jobs', deliveryDelay: delay }], [])
    assert.equal(draft[0].deliveryDelay, delay)
    const historical = workerQueueHistoryDraft([{ name: 'JOBS', type: 'queue', queueName: 'jobs', queueEditable: true }], [{ name: 'JOBS', type: 'queue', queue_name: 'jobs', delivery_delay: delay }])
    assert.equal(historical.rows[0].action, 'set')
    assert.equal(historical.rows[0].deliveryDelay, delay)
  }
  for (const delay of [null, NaN, '0', 1.5, -1, 86401]) {
    assert.equal(validWorkerQueueDelay(delay), false)
    assert.throws(() => workerQueueBuildDraft([], [{ name: 'JOBS', queueName: 'jobs', deliveryDelay: delay }], []), /延迟/)
    const draft = workerQueueHistoryDraft([], [{ name: 'JOBS', type: 'queue', queue_name: 'jobs', delivery_delay: delay }])
    assert.deepEqual(draft.rows, [])
    assert.deepEqual(draft.skipped, ['JOBS'])
  }
  const rows = workerQueueRows([{ name: 'JOBS', type: 'queue', queueName: 'jobs', queueEditable: true, deliveryDelay: 0 }])
  const restored = workerQueueHistoryDraft([{ name: 'JOBS', type: 'queue', queueName: 'jobs', queueEditable: true, deliveryDelay: 0 }], [{ name: 'JOBS', type: 'queue', queue_name: 'jobs' }]).rows
  assert.equal(restored[0].action, 'set')
  assert.equal(restored[0].deliveryDelay, undefined)
  restored[0].queueId = 'b'.repeat(32)
  assert.equal(Object.hasOwn(workerQueueChanges(restored)[0], 'deliveryDelay'), false)
  assert.equal(workerQueueBuildDraft(rows, [{ name: 'JOBS', queueName: 'jobs' }], [])[0].deliveryDelay, undefined)
  rows[0].action = 'delete'
  assert.deepEqual(workerQueueChanges(rows), [{ name: 'JOBS', action: 'delete' }])
})

test('queue producer changes preserve keep, require explicit removal and exact IDs', () => {
  const rows = workerQueueRows([{ name: 'JOBS', type: 'queue', queueName: 'jobs', queueEditable: true }])
  assert.deepEqual(workerQueueChanges(rows), [])
  rows[0].action = 'delete'
  assert.deepEqual(workerQueueChanges(rows), [{ name: 'JOBS', action: 'delete' }])
  rows[0].action = 'set'; rows[0].queueId = 'b'.repeat(32)
  assert.deepEqual(workerQueueChanges(rows), [{ name: 'JOBS', action: 'set', queueName: 'jobs', queueId: 'b'.repeat(32) }])
  for (const name of ['', ' jobs', 'jobs\n', '\ud800', 'a'.repeat(257)]) assert.equal(validWorkerQueueName(name), false)
  assert.equal(validWorkerQueueName('jobs'), true)
  assert.equal(validWorkerQueueName('消息'), true)
})

test('queue source defaults are opt-in and merge atomically with other binding types', () => {
  const built = { bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: btoa('export default {}') }] }, receipt: { params: { services: [{ name: 'API', service: 'api' }], queues: [{ name: 'JOBS', queueName: 'jobs' }] } } }
  const current = { services: [], queues: [], bindings: [] }
  assert.deepEqual(workerSourceDraft(built, false, current).queues, [])
  const draft = workerSourceDraft(built, true, current, true)
  assert.equal(draft.services[0].service, 'api')
  assert.equal(draft.queues[0].queueName, 'jobs')
  assert.equal(draft.queues[0].queueId, '')
  assert.deepEqual(current.queues, [])
  built.receipt.params.queues[0].name = 'API'
  assert.throws(() => workerSourceDraft(built, true, current, true), /冲突/)
  assert.deepEqual(current.services, [])
  assert.deepEqual(current.queues, [])
  assert.throws(() => workerQueueBuildDraft([], [{ name: 'JOBS', queueName: 'jobs' }], ['JOBS']), /冲突/)
  assert.throws(() => workerQueueBuildDraft([{ name: 'JOBS', editable: false }], [{ name: 'JOBS', queueName: 'jobs' }], []), /扩展/)
})

test('queue history drafts resolve IDs afresh and retain extensions and other binding types', () => {
  const current = [{ name: 'JOBS', type: 'queue', queueName: 'current', queueEditable: true }, { name: 'EXTRA', type: 'queue', queueName: 'extra', queueEditable: false }, { name: 'REMOVE', type: 'queue', queueName: 'remove', queueEditable: true }, { name: 'OTHER', type: 'plain_text', text: 'keep' }]
  const bindings = [{ name: 'JOBS', type: 'queue', queue_name: 'old' }, { name: 'EXTRA', type: 'queue', queue_name: 'old', delivery_delay: 0 }, { name: 'ADD', type: 'queue', queue_name: 'added' }, { name: 'OTHER', type: 'queue', queue_name: 'other' }]
  const draft = workerQueueHistoryDraft(current, bindings)
  assert.equal(draft.rows.find(row => row.name === 'JOBS').queueId, '')
  assert.equal(draft.rows.find(row => row.name === 'JOBS').action, 'set')
  assert.equal(draft.rows.find(row => row.name === 'EXTRA').action, 'keep')
  assert.equal(draft.rows.find(row => row.name === 'REMOVE').action, 'delete')
  assert.equal(draft.rows.find(row => row.name === 'ADD').existing, false)
  assert.deepEqual(draft.skipped.sort(), ['EXTRA', 'OTHER'])
  assert.deepEqual(createWorkerHistoryDraft(current, { compatibility_date: '2026-01-01', bindings }).queues, draft.rows)
})
