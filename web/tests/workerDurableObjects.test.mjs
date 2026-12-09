import test from 'node:test'
import assert from 'node:assert/strict'
import { validWorkerDurableObject, workerDurableObjectRows, workerDurableObjectChanges } from '../src/workerDurableObjects.mjs'
import { createWorkerHistoryDraft } from '../src/workerHistoryDraft.mjs'
import { workerSourceDraft } from '../src/workerSourceDraft.mjs'

const id = 'd'.repeat(32), next = 'e'.repeat(32)
test('DO class names support 128 ASCII identifier characters and $ independently of binding names', () => {
  for (const className of ['ChatRoom', 'Room' + 'x'.repeat(61), 'Room' + 'x'.repeat(124), '$Room', 'Room$Instance', '_Room']) {
    assert.ok(validWorkerDurableObject(id, className, 'rooms'), className)
    const draft = createWorkerHistoryDraft([], { compatibility_date: '2026-01-01', bindings: [{ name: 'ROOM', type: 'durable_object_namespace', namespace_id: id, class_name: className, script_name: 'rooms' }] })
    assert.deepEqual(draft.skipped, [])
    assert.deepEqual(workerDurableObjectChanges(draft.durableObjects), [{ name: 'ROOM', action: 'set', namespaceId: id, className, scriptName: 'rooms' }])
  }
  for (const className of ['', 'x'.repeat(129), '1Room', 'bad.class', 'bad-class', 'Room ', ' Room', 'Room\n', 'Room\0']) assert.equal(validWorkerDurableObject(id, className, 'rooms'), false, JSON.stringify(className))
})

test('DO namespace validation and explicit changes omit retained values', () => {
  assert.ok(validWorkerDurableObject(id, 'ChatRoom', 'rooms'))
  assert.ok(validWorkerDurableObject(id, 'ChatRoom'))
  for (const args of [['bad', 'ChatRoom', 'rooms'], [id, 'bad.class', 'rooms'], [id, 'ChatRoom', '../rooms'], [id, 42, 'rooms']]) assert.equal(validWorkerDurableObject(...args), false)
  const rows = workerDurableObjectRows([{ name: 'ROOM', type: 'durable_object_namespace', namespaceId: id, className: 'ChatRoom', scriptName: 'rooms', durableObjectEditable: true }, { name: 'KEY', type: 'secret_text' }])
  assert.deepEqual(workerDurableObjectChanges(rows), [])
  rows[0].action = 'delete'
  assert.deepEqual(workerDurableObjectChanges(rows), [{ name: 'ROOM', action: 'delete' }])
  rows[0].action = 'set'; rows[0].scriptName = ''
  assert.deepEqual(workerDurableObjectChanges(rows), [{ name: 'ROOM', action: 'set', namespaceId: id, className: 'ChatRoom' }])
})

test('history stages namespace references without migrations, secrets or type replacement', () => {
  const current = [{ name: 'ROOM', type: 'durable_object_namespace', namespaceId: next, className: 'NextRoom', scriptName: 'rooms', durableObjectEditable: true }, { name: 'REMOVE', type: 'durable_object_namespace', namespaceId: next, className: 'NextRoom', durableObjectEditable: true }, { name: 'KEY', type: 'secret_text' }]
  const before = structuredClone(current)
  const draft = createWorkerHistoryDraft(current, { compatibility_date: '2026-01-01', bindings: [{ name: 'ROOM', type: 'durable_object_namespace', namespace_id: id, class_name: 'ChatRoom', script_name: 'rooms' }, { name: 'ADD', type: 'durable_object_namespace', namespace_id: id, class_name: 'ChatRoom' }, { name: 'KEY', type: 'durable_object_namespace', namespace_id: id, class_name: 'ChatRoom' }, { name: 'OPAQUE', type: 'durable_object_namespace', namespace_id: id, class_name: 'ChatRoom', future: 'must-not-copy' }] })
  assert.deepEqual(workerDurableObjectChanges(draft.durableObjects), [{ name: 'ROOM', action: 'set', namespaceId: id, className: 'ChatRoom', scriptName: 'rooms' }, { name: 'REMOVE', action: 'delete' }, { name: 'ADD', action: 'set', namespaceId: id, className: 'ChatRoom' }])
  assert.deepEqual(new Set(draft.skipped), new Set(['KEY', 'OPAQUE']))
  assert.equal(draft.bindings[0].action, 'keep')
  assert.ok(!JSON.stringify(draft).includes('must-not-copy'))
  assert.deepEqual(current, before)
})

test('source service and Assets drafts cannot overwrite DO bindings', () => {
  const result = { bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }, receipt: { params: { services: [{ name: 'ROOM', service: 'api' }] } } }
  const current = { services: [], bindings: [{ name: 'ROOM', type: 'durable_object_namespace' }] }
  assert.throws(() => workerSourceDraft(result, true, current), /冲突/)
  result.assets = { binding: 'ROOM' }
  assert.throws(() => workerSourceDraft(result, false, current), /冲突/)
})
