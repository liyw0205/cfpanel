import test from 'node:test'
import assert from 'node:assert/strict'
import { validWorkerService, workerServiceRows, workerServiceChanges } from '../src/workerServices.mjs'
import { createWorkerHistoryDraft } from '../src/workerHistoryDraft.mjs'

test('service target validation and changes omit keep and deletion values', () => {
  assert.ok(validWorkerService('internal-api', 'Api'))
  for (const [service, entrypoint] of [['../api', ''], ['api', 'bad.entry'], ['', ''], ['api', 42]]) assert.equal(validWorkerService(service, entrypoint), false)
  const rows = workerServiceRows([{ name: 'API', type: 'service', service: 'api', serviceEditable: true }, { name: 'KEEP', type: 'service', service: 'legacy', serviceEditable: false }, { name: 'KEY', type: 'secret_text' }])
  assert.equal(rows.length, 2)
  assert.deepEqual(workerServiceChanges(rows), [])
  rows[0].action = 'delete'
  assert.deepEqual(workerServiceChanges(rows), [{ name: 'API', action: 'delete' }])
  rows[0].action = 'set'; rows[0].entrypoint = 'Api'
  assert.deepEqual(workerServiceChanges(rows), [{ name: 'API', action: 'set', service: 'api', entrypoint: 'Api' }])
})

test('history explicitly stages service changes while preserving extensions and type conflicts', () => {
  const current = [
    { name: 'API', type: 'service', service: 'new-api', entrypoint: 'Api', serviceEditable: true },
    { name: 'REMOVED', type: 'service', service: 'api', serviceEditable: true },
    { name: 'LEGACY', type: 'service', service: 'api', serviceEditable: false },
    { name: 'KEY', type: 'secret_text' }, { name: 'DATA', type: 'kv_namespace' },
  ]
  const settings = { compatibility_date: '2026-01-01', bindings: [
    { name: 'API', type: 'service', service: 'old-api' },
    { name: 'ADDED', type: 'service', service: 'api', entrypoint: 'Api' },
    { name: 'LEGACY', type: 'service', service: 'old-api', environment: 'production' },
    { name: 'UNKNOWN', type: 'service', service: 'api', future: 'must-not-copy' },
    { name: 'KEY', type: 'service', service: 'api' }, { name: 'DATA', type: 'service', service: 'api' },
  ] }
  const draft = createWorkerHistoryDraft(current, settings)
  assert.deepEqual(workerServiceChanges(draft.services), [
    { name: 'API', action: 'set', service: 'old-api' }, { name: 'REMOVED', action: 'delete' },
    { name: 'ADDED', action: 'set', service: 'api', entrypoint: 'Api' },
  ])
  assert.deepEqual(new Set(draft.skipped), new Set(['LEGACY', 'UNKNOWN', 'KEY', 'DATA']))
  assert.ok(!JSON.stringify(draft).includes('must-not-copy'))
  assert.equal(draft.bindings[0].action, 'keep')
  assert.equal(current[0].service, 'new-api')
})
