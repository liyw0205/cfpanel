import test from 'node:test'
import assert from 'node:assert/strict'
import { validateWorkerDurableObjectClasses, workerDurableObjectClasses } from '../src/workerDurableObjectClasses.mjs'
import { createTaskFeedbackTracker } from '../src/taskFeedback.ts'

test('new SQLite DO classes use separate class and binding name rules', () => {
  for (const className of ['ChatRoom', '$Room', 'Room' + 'x'.repeat(124)]) assert.equal(validateWorkerDurableObjectClasses([{ name: 'ROOM', className }]), '')
  for (const row of [{ name: '$ROOM', className: 'ChatRoom' }, { name: 'ROOM', className: 'x'.repeat(129) }, { name: 'ROOM', className: '坏类名' }]) assert.ok(validateWorkerDurableObjectClasses([row]))
  assert.deepEqual(workerDurableObjectClasses([{ name: ' ROOM ', className: ' ChatRoom ' }]), [{ name: 'ROOM', className: 'ChatRoom' }])
  assert.equal(validateWorkerDurableObjectClasses([]), '')
})

test('class creation rejects duplicate bindings, duplicate classes and total binding overflow', () => {
  const row = { name: 'ROOM', className: 'ChatRoom' }
  assert.ok(validateWorkerDurableObjectClasses([row], ['ROOM']))
  assert.ok(validateWorkerDurableObjectClasses([row, row]))
  assert.ok(validateWorkerDurableObjectClasses([row, { ...row, name: 'OTHER' }]))
  assert.equal(validateWorkerDurableObjectClasses([row], [], 99), '')
  assert.ok(validateWorkerDurableObjectClasses([row], [], 100))
})

test('DO creation advisories surface once and unknown outcomes never imply success', () => {
  for (const [field, kind] of [['warnings', 'alert'], ['info', 'status']]) {
    const tracker = createTaskFeedbackTracker()
    const task = { taskId: field, kind: 'apps.worker.create', state: 'succeeded', result: { exportsReconciliation: { [field]: [{ message: 'fixture' }] } } }
    const feedback = tracker.accept(task)
    assert.equal(feedback.kind, kind)
    assert.match(feedback.message, /日志/)
    assert.equal(tracker.accept(task), undefined)
  }
  const unknown = createTaskFeedbackTracker().accept({ taskId: 'unknown', kind: 'apps.worker.create', state: 'partial', result: { verifyRequired: true } })
  assert.equal(unknown.kind, 'alert')
  assert.match(unknown.message, /不要重复提交/)
  assert.doesNotMatch(unknown.message, /成功/)
})
