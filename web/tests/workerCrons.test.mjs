import test from 'node:test'
import assert from 'node:assert/strict'
import { normalizeWorkerCrons, workerCronSourceDraft, workerCronHistoryDraft } from '../src/workerCrons.mjs'
import { createTaskFeedbackTracker, isQuietTask, taskCategory, taskNames } from '../src/taskFeedback.ts'

test('Cron normalization matches backend input boundaries without parsing Cloudflare semantics', () => {
  const input = [' 0\t0 * * mon ', '*/5 * * * *', '0 0 L * *']
  assert.deepEqual(normalizeWorkerCrons(input), ['*/5 * * * *', '0 0 * * MON', '0 0 L * *'])
  assert.deepEqual(input, [' 0\t0 * * mon ', '*/5 * * * *', '0 0 L * *'])
  assert.deepEqual(normalizeWorkerCrons(['99 99 * * *']), ['99 99 * * *'])
})

test('Cron drafts reject missing, malformed, duplicate and oversized arrays', () => {
  for (const value of [undefined, null, {}, '* * * * *', [null], [1], ['* * * *'], ['* * * * * *'], ['* * * * *\n'], ['* * * * 😀'], ['* * * * *;'], ['0 0 * * mon', '0 0 * * MON'], [' '.repeat(129) + '* * * * *'], Array(1001).fill('* * * * *'), Array(1)]) {
    assert.throws(() => normalizeWorkerCrons(value), /Cron/)
  }
})

test('explicit empty Cron arrays remain distinct from absent source configuration', () => {
  assert.deepEqual(normalizeWorkerCrons([]), [])
  assert.deepEqual(workerCronSourceDraft({ crons: [] }), [])
  for (const value of [undefined, null, {}, { crons: null }, { crons: undefined }]) assert.throws(() => workerCronSourceDraft(value))
})

test('source Cron drafts only accept supported configuration and return a detached draft', () => {
  const source = { crons: ['0 0 * * MON'] }
  const draft = workerCronSourceDraft(source)
  draft.push('*/5 * * * *')
  assert.deepEqual(source.crons, ['0 0 * * MON'])
  for (const value of [[], { crons: [], future: true }, { schedules: [] }, { crons: ['* * * *'] }]) assert.throws(() => workerCronSourceDraft(value))
})

test('independent Cron history supports classic and Module scripts without version IDs', () => {
  for (const scriptType of ['modules', 'service_worker']) {
    const detail = { schema: 3, accountId: 'a'.repeat(32), name: 'worker', scriptType, entry: { purpose: 'cron', hasCronSnapshot: true, versionId: '', deploymentId: '' }, crons: [] }
    assert.deepEqual(workerCronHistoryDraft(detail, detail.accountId, detail.name), [])
    detail.crons = ['0 0 * * MON']
    assert.deepEqual(workerCronHistoryDraft(detail, detail.accountId, detail.name), detail.crons)
    for (const value of [{ ...detail, schema: 2 }, { ...detail, accountId: 'other' }, { ...detail, name: 'other' }, { ...detail, scriptType: 'future' }, { ...detail, entry: { purpose: 'delete', hasCronSnapshot: true } }, { ...detail, entry: { purpose: 'cron' } }, { ...detail, crons: undefined }, { ...detail, crons: ['0 0 * * mon'] }, { ...detail, crons: ['0 0 * * MON', '*/5 * * * *'] }]) assert.throws(() => workerCronHistoryDraft(value, detail.accountId, detail.name))
    assert.throws(() => workerCronHistoryDraft({ ...detail, accountId: undefined }, undefined, detail.name))
  }
})

test('Cron task feedback is categorized, quiet on refresh and explicit about unknown writes', () => {
  const task = (kind, state, result = {}) => ({ taskId: kind, kind, state, result })
  assert.equal(taskCategory('apps.worker.crons.configure'), 'applications')
  assert.equal(taskNames['apps.worker.crons.configure'], '保存 Worker Cron')
  assert.equal(isQuietTask(task('apps.worker.crons.refresh', 'failed')), true)
  assert.equal(createTaskFeedbackTracker().accept(task('apps.worker.crons.refresh', 'failed')), undefined)
  assert.match(createTaskFeedbackTracker().accept(task('apps.worker.crons.configure', 'succeeded')).message, /保存并核验成功/)
  assert.match(createTaskFeedbackTracker().accept(task('apps.worker.crons.configure', 'partial', { verifyRequired: true })).message, /待核验.*未重复提交/)
  assert.match(createTaskFeedbackTracker().accept(task('apps.worker.crons.acknowledge', 'succeeded')).message, /接受成功.*未重复修改/)
})
