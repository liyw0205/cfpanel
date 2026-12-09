import test from 'node:test'
import assert from 'node:assert/strict'
import { workerResourceBuildDraft } from '../src/workerResourceSource.mjs'
import { workerSourceDraft } from '../src/workerSourceDraft.mjs'
import { createPagesConfigDraft, pagesConfigChange, pagesResourceSourceDraft } from '../src/pagesConfig.mjs'

const kv = { name: 'CACHE', type: 'kv_namespace', resource: 'b'.repeat(32) }
const db = { name: 'DB', type: 'd1', resource: '11111111-2222-4333-8444-555555555555' }
const bucket = { name: 'FILES', type: 'r2_bucket', resource: 'source-files', jurisdiction: 'eu' }
const row = (item = kv) => ({ ...item, jurisdiction: item.jurisdiction || '', action: 'keep', existing: true, editable: true })

test('resource source drafts preserve unrelated bindings and merge all supported types without mutating input', () => {
  const rows = [row({ ...kv, name: 'KEEP' }), row({ ...kv, resource: 'c'.repeat(32) })], before = structuredClone(rows)
  const result = workerResourceBuildDraft(rows, [kv, db, bucket], [])
  assert.deepEqual(rows, before)
  assert.deepEqual(result[0], rows[0])
  assert.equal(result[1].action, 'set')
  assert.equal(result[1].resource, kv.resource)
  assert.deepEqual(result[3], { ...bucket, action: 'set', existing: false, editable: true })
  assert.equal(workerResourceBuildDraft([row()], [kv], [])[0].action, 'keep')
  assert.equal(workerResourceBuildDraft([{ ...row(), action: 'delete' }], [kv], [])[0].action, 'set')
})

test('resource conflicts, readonly or changed types and malformed references reject the entire draft', () => {
  for (const rows of [[{ ...row(), editable: false }], [row({ ...db, name: 'CACHE' })]]) {
    const before = structuredClone(rows)
    assert.throws(() => workerResourceBuildDraft(rows, [bucket, kv], []), /只读|类型不同/)
    assert.deepEqual(rows, before)
  }
  assert.throws(() => workerResourceBuildDraft([], [kv], ['CACHE']), /冲突/)
  for (const resources of [[kv, kv], [{ ...kv, resource: 'invalid' }], [{ ...db, jurisdiction: 'eu' }], [{ ...bucket, jurisdiction: 'invalid' }], [{ ...kv, name: 'bad-name' }], Array.from({ length: 101 }, (_, i) => ({ ...kv, name: `CACHE_${i}` }))]) assert.throws(() => workerResourceBuildDraft([], resources, []))
})

test('Worker resource defaults require explicit selection and old source receipts remain compatible', () => {
  const result = { bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: btoa('export default {}') }] }, receipt: { params: { resources: [kv, db, bucket] } } }
  const current = { services: [], queues: [], bindings: [], resources: [row({ ...kv, name: 'KEEP' })] }
  assert.deepEqual(workerSourceDraft(result, false, current).resources, current.resources)
  assert.equal(workerSourceDraft(result, false, current, false, true).resources.length, 4)
  for (const context of [{ bindings: [{ name: 'CACHE', type: 'secret_text' }] }, { assetsBinding: 'CACHE' }, { services: [{ name: 'CACHE', service: 'api' }] }, { queues: [{ name: 'CACHE', queueName: 'jobs' }] }]) assert.throws(() => workerSourceDraft(result, false, { ...current, ...context }, false, true), /冲突/)
  delete result.receipt.params.resources
  assert.deepEqual(workerSourceDraft(result, false, current, false, true).resources, current.resources)
})

test('Pages resource source drafts require matching environment, preserve other fields and remain unsaved', () => {
  const env = { variables: [{ name: 'MODE', type: 'plain_text', value: 'preview', editable: true }], resources: [], services: [], bindingNames: ['MODE'] }
  const draft = createPagesConfigDraft(env), before = structuredClone(draft)
  const source = { environment: 'preview', receipt: { params: { target: 'pages', resources: [kv, db, bucket] } } }
  const result = pagesResourceSourceDraft(draft, env, source, 'preview')
  assert.deepEqual(draft, before)
  assert.deepEqual(result.variables, draft.variables)
  assert.equal(pagesConfigChange(result, 'preview').resources.length, 3)
  assert.deepEqual(pagesConfigChange(result, 'preview').variables, [])
  assert.throws(() => pagesResourceSourceDraft(draft, env, source, 'production'), /环境不一致/)
  assert.throws(() => pagesResourceSourceDraft(draft, { ...env, wranglerManaged: true }, source, 'preview'), /Wrangler/)
  assert.throws(() => pagesResourceSourceDraft(draft, { ...env, bindingNames: ['CACHE'] }, source, 'preview'), /冲突/)
  assert.throws(() => pagesResourceSourceDraft(draft, env, { ...source, receipt: { params: { target: 'workers', resources: [kv] } } }, 'preview'), /环境不一致/)
  assert.throws(() => pagesResourceSourceDraft(draft, env, { ...source, receipt: { params: { target: 'pages' } } }, 'preview'), /没有资源配置/)
})
