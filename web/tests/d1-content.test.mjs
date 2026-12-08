import { test } from 'node:test'
import assert from 'node:assert/strict'
import { d1Cell } from '../src/d1Content.ts'
import { createTaskFeedbackTracker, taskCategory } from '../src/taskFeedback.ts'

test('D1 cells preserve upstream integers and distinguish SQL NULL from text', () => {
  assert.equal(d1Cell('9007199254740993'), '9007199254740993')
  assert.equal(d1Cell('1.234567890123456789'), '1.234567890123456789')
  assert.equal(d1Cell('"null"'), 'null')
  assert.equal(d1Cell('null'), 'NULL')
  assert.equal(d1Cell('""'), '')
  assert.equal(d1Cell('[0,255]'), '[0,255]')
  assert.equal(d1Cell('"<script>not HTML</script>"'), '<script>not HTML</script>')
})

test('D1 export feedback points to download without claiming restore or actual download', () => {
  const kind = 'apps.resources.d1.export'
  assert.equal(taskCategory(kind), 'applications')
  const tracker = createTaskFeedbackTracker()
  const result = tracker.accept({ taskId: 'export', kind, state: 'succeeded' })
  assert.match(result.message, /生成成功.*下载 SQL/)
  assert.doesNotMatch(result.message, /恢复|已下载/)
  for (const state of ['failed', 'interrupted']) {
    assert.doesNotMatch(createTaskFeedbackTracker().accept({ taskId: 'export', kind, state }).message, /生成成功/)
  }
})
