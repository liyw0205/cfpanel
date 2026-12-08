import test from 'node:test'
import assert from 'node:assert/strict'
import { workerSourceDraft } from '../src/workerSourceDraft.mjs'

const result = () => ({ bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: btoa('export default {}') }] }, receipt: { params: { services: [{ name: 'API', service: 'api' }] } } })
const context = () => ({ services: [], bindings: [], assetsBinding: '' })

test('service defaults require explicit selection, old build receipts remain valid', () => {
  const current = context(), built = result()
  current.services = [{ name: 'KEEP', service: 'keep', entrypoint: '', action: 'keep', existing: true, editable: true }]
  assert.deepEqual(workerSourceDraft(built, false, current).services, current.services)
  assert.equal(workerSourceDraft(built, true, current).services.length, 2)
  delete built.receipt.params.services
  assert.deepEqual(workerSourceDraft(built, true, current).services, current.services)
})

test('bundle, service and Assets conflicts fail without publishing partial drafts', () => {
  const current = context(), built = result(), before = structuredClone(built)
  current.bindings = [{ name: 'API', type: 'plain_text' }]
  assert.throws(() => workerSourceDraft(built, true, current), /冲突/)
  assert.deepEqual(built, before)
  assert.equal(current.services.length, 0)
  current.bindings = []
  current.assetsBinding = 'API'
  assert.throws(() => workerSourceDraft(built, true, current), /冲突/)
  current.assetsBinding = ''
  current.services = [{ name: 'ASSETS', service: 'api', action: 'keep', existing: true, editable: true }]
  built.assets = { binding: 'ASSETS' }
  assert.throws(() => workerSourceDraft(built, false, current), /冲突/)
  delete built.assets
  built.bundle.mainModule = 'missing.js'
  assert.throws(() => workerSourceDraft(built, true, current))
})
