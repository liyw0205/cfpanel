import test from 'node:test'
import assert from 'node:assert/strict'
import { workerDurableObjectBuildDraft } from '../src/workerDurableObjectSource.mjs'
import { workerSourceDraft } from '../src/workerSourceDraft.mjs'

const local = { name: 'ROOM', className: '$Room' }
const external = { name: 'REMOTE', className: 'Room', scriptName: 'rooms' }
const namespaces = [{ id: 'a'.repeat(32), class: '$Room', script: 'caller' }, { id: 'b'.repeat(32), class: 'Room', script: 'rooms' }]
const row = (overrides = {}) => ({ name: 'ROOM', namespaceId: 'a'.repeat(32), className: '$Room', scriptName: '', action: 'keep', existing: true, editable: true, ...overrides })
const build = (bindings = [local, external]) => ({ bundle: { mainModule: 'built.js', modules: [{ name: 'built.js', type: 'esm', content: btoa('export default {}') }] }, receipt: { params: { durableObjects: bindings } } })
const current = (overrides = {}) => ({ services: [], queues: [], resources: [], variables: [], bindings: [], durableObjects: [], classes: [], namespaces, workerName: 'caller', ...overrides })
const load = (result, state) => workerSourceDraft(result, false, state, false, false, false, true)

test('source DO drafts match local and external classes exactly without mutating existing rows', () => {
  const rows = [row({ name: 'KEEP' }), row({ namespaceId: 'c'.repeat(32) })], before = structuredClone(rows)
  const draft = workerDurableObjectBuildDraft(rows, [local, external], [], namespaces, 'caller')
  assert.deepEqual(rows, before)
  assert.deepEqual(draft[0], before[0])
  assert.deepEqual(draft[1], row({ action: 'set' }))
  assert.deepEqual(draft[2], { name: 'REMOTE', namespaceId: 'b'.repeat(32), className: 'Room', scriptName: 'rooms', action: 'set', existing: false, editable: true })
  assert.equal(workerDurableObjectBuildDraft([row()], [local], [], namespaces, 'caller')[0].action, 'keep')
  assert.equal(workerDurableObjectBuildDraft([row({ action: 'delete' })], [local], [], namespaces, 'caller')[0].action, 'set')
  assert.equal(workerDurableObjectBuildDraft([], [{ ...local, scriptName: 'caller' }], [], namespaces, 'caller')[0].scriptName, '')
})

test('source DO can reuse explicitly configured new local SQLite classes but never creates them', () => {
  const classes = [{ name: 'ROOM', className: '$Room' }], before = structuredClone(classes)
  assert.deepEqual(workerDurableObjectBuildDraft([], [local], [], [], 'caller', classes), [])
  assert.deepEqual(classes, before)
  for (const bindings of [[{ ...local, className: 'Other' }], [{ ...local, scriptName: 'rooms' }]]) assert.throws(() => workerDurableObjectBuildDraft([], bindings, [], namespaces, 'caller', classes), /新建类配置冲突/)
  assert.throws(() => workerDurableObjectBuildDraft([row()], [local], [], namespaces, 'caller', classes), /新建类配置冲突/)
  assert.throws(() => workerDurableObjectBuildDraft([], [local], [], namespaces, ''), /需要先填写/)
})

test('source DO rejects malformed names and references rather than coercing their types', () => {
  for (const name of [NaN, Infinity, 123, null, undefined, '', 'bad-name', 'ROOM\n', 'A'.repeat(65)]) {
    assert.throws(() => workerDurableObjectBuildDraft([], [{ ...local, name }], [], namespaces, 'caller'), /名称、类或脚本无效/)
  }
  for (const bindings of [null, {}, [null], [local, local], [{ ...local, namespaceId: 'a'.repeat(32) }], [{ ...local, className: 42 }], [{ ...local, scriptName: null }], [{ ...local, environment: null }]]) assert.throws(() => workerDurableObjectBuildDraft([], bindings, [], namespaces, 'caller'))
})

test('source DO refuses ambiguous or missing namespaces and legacy target environments', () => {
  for (const items of [[], [{ ...namespaces[0], script: 'other' }], [{ ...namespaces[0], class: 'Other' }], [{ ...namespaces[0], id: 'invalid' }], [namespaces[0], { ...namespaces[0], id: 'c'.repeat(32) }]]) assert.throws(() => workerDurableObjectBuildDraft([], [local], [], items, 'caller'), /唯一命名空间/)
  assert.throws(() => workerDurableObjectBuildDraft([], [{ ...external, environment: 'legacy' }], [], namespaces, 'caller'), /不能忽略环境/)
  assert.equal(workerDurableObjectBuildDraft([], [{ ...external, environment: '' }], [], namespaces, 'caller')[0].scriptName, 'rooms')
})

test('source DO conflicts and readonly rows reject the entire merge without changing input', () => {
  const rows = [row({ editable: false })], before = structuredClone(rows)
  assert.throws(() => workerDurableObjectBuildDraft(rows, [external, local], [], namespaces, 'caller'), /只读/)
  assert.deepEqual(rows, before)
  assert.throws(() => workerDurableObjectBuildDraft([], [local], ['ROOM'], namespaces, 'caller'), /冲突/)
  for (const state of [current({ bindings: [{ name: 'ROOM', type: 'future' }] }), current({ variables: [{ name: 'ROOM', type: 'secret_text', action: 'keep' }] }), current({ resources: [{ name: 'ROOM', type: 'kv_namespace' }] }), current({ services: [{ name: 'ROOM', service: 'api' }] }), current({ queues: [{ name: 'ROOM', queueName: 'jobs' }] }), current({ assetsBinding: 'ROOM' })]) {
    const previous = structuredClone(state)
    assert.throws(() => load(build(), state), /冲突/)
    assert.deepEqual(state, previous)
  }
})

test('Worker DO source loading is opt-in and old receipts retain existing DO and new classes', () => {
  const state = current({ durableObjects: [row({ name: 'KEEP' })], classes: [{ name: 'NEW', className: 'NewRoom' }] }), before = structuredClone(state)
  assert.deepEqual(workerSourceDraft(build(), false, state).durableObjects, state.durableObjects)
  assert.deepEqual(load({ ...build(), receipt: { params: {} } }, state).durableObjects, state.durableObjects)
  assert.equal(load(build(), state).durableObjects.length, 3)
  assert.deepEqual(state, before)
  const conflicting = build([external, { ...local, environment: 'legacy' }])
  assert.throws(() => load(conflicting, state), /不能忽略环境/)
  assert.deepEqual(state, before)
})

test('source DO and all combined bindings enforce the existing 100 binding limit', () => {
  const bindings = Array.from({ length: 100 }, (_, i) => ({ ...local, name: `ROOM_${i}` }))
  assert.equal(workerDurableObjectBuildDraft([], bindings, [], namespaces, 'caller').length, 100)
  assert.throws(() => workerDurableObjectBuildDraft([], [...bindings, external], [], namespaces, 'caller'), /无效/)
  assert.throws(() => workerDurableObjectBuildDraft([row({ name: 'KEEP' })], bindings, [], namespaces, 'caller'), /超过 100/)
  assert.throws(() => load(build(bindings), current({ services: [{ name: 'SERVICE', service: 'api' }] })), /超过 100/)
})
