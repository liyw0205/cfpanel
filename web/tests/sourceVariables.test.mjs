import test from 'node:test'
import assert from 'node:assert/strict'
import { validateSourceVariables, sourceVariableBuildDraft, sourceVariableResult, workerVariableDraftError } from '../src/sourceVariables.mjs'
import { workerSourceDraft } from '../src/workerSourceDraft.mjs'
import { createPagesConfigDraft, pagesVariableSourceDraft, pagesConfigChange } from '../src/pagesConfig.mjs'

const text = { name: 'TEXT', type: 'plain_text', value: 'source text' }
const json = { name: 'CONFIG', type: 'json', value: '{"number":9007199254740993,"enabled":false}' }
const row = value => ({ ...value, action: 'keep', existing: true, editable: true })
const result = (variables = [text, json], target = 'workers') => ({
  receipt: { buildId: 'b'.repeat(24), artifactSha256: 'a'.repeat(64), params: { sourceId: 'c'.repeat(64), target, root: '.', config: 'wrangler.jsonc', environment: 'staging', variables: variables.map(({ name, type }) => ({ name, type, valueSha256: 'd'.repeat(64) })) } },
  variables, bundle: { mainModule: 'built.js', modules: [{ name: 'built.js', type: 'esm', content: btoa('export default {}') }] },
})

test('source variable types, bytes, duplicate names and exact JSON text are validated', () => {
  validateSourceVariables([text, json, { name: 'EMPTY', type: 'plain_text', value: '' }])
  for (const variables of [[text, text], [{ ...text, name: undefined }], [{ ...text, name: 'bad-name' }], [{ ...text, type: 'secret_text' }], [{ ...json, value: '{' }], [{ ...text, value: 'x'.repeat(16385) }], [{ ...text, value: '中'.repeat(5462) }], Array.from({ length: 9 }, (_, i) => ({ ...text, name: `V${i}`, value: 'x'.repeat(16384) })), Array.from({ length: 101 }, (_, i) => ({ ...text, name: `V${i}` }))]) assert.throws(() => validateSourceVariables(variables))
  assert.equal(sourceVariableBuildDraft([], [json], [])[0].value, json.value)
})

test('variable source merge preserves input and unrelated rows, requires explicit replacement, and is atomic', () => {
  const rows = [row({ ...text, name: 'KEEP' }), row({ ...text, value: 'old' }), row({ ...json, action: 'keep' })], before = structuredClone(rows)
  const merged = sourceVariableBuildDraft(rows, [text, json], [])
  assert.deepEqual(rows, before)
  assert.deepEqual(merged[0], rows[0])
  assert.equal(merged[1].action, 'set')
  assert.equal(merged[2].action, 'keep')
  assert.equal(sourceVariableBuildDraft([{ ...row(text), action: 'delete' }], [text], [])[0].action, 'set')
  for (const rows of [[row({ ...text, type: 'secret_text' })], [{ ...row(text), editable: false }], [row({ ...text, type: 'json', value: '{}' })]]) {
    const before = structuredClone(rows)
    assert.throws(() => sourceVariableBuildDraft(rows, [json, text], []), /只读|类型不同/)
    assert.deepEqual(rows, before)
  }
  assert.throws(() => sourceVariableBuildDraft([], [text], ['TEXT']), /冲突/)
})

test('result matching rejects another source, environment, receipt, missing or mismatched variable set', () => {
  const built = result()
  assert.deepEqual(sourceVariableResult(built.receipt, built), built.variables)
  for (const key of ['sourceId', 'target', 'root', 'config', 'environment']) {
    const mismatch = structuredClone(built)
    mismatch.receipt.params[key] = 'other'
    assert.throws(() => sourceVariableResult(built.receipt, mismatch), /来源不一致/)
  }
  for (const key of ['buildId', 'artifactSha256']) {
    const mismatch = structuredClone(built)
    mismatch.receipt[key] = 'other'
    assert.throws(() => sourceVariableResult(built.receipt, mismatch), /来源不一致/)
  }
  assert.throws(() => sourceVariableResult(built.receipt, { ...built, variables: [text] }), /不完整/)
  assert.throws(() => sourceVariableResult(built.receipt, { ...built, variables: [json, text] }), /不完整/)
  assert.throws(() => sourceVariableResult(built.receipt, undefined), /来源不一致/)
})

test('Worker source variables are opt-in and conflicts never partially load code or other bindings', () => {
  const built = result(), current = { services: [], queues: [], resources: [], bindings: [], variables: [row({ ...text, name: 'KEEP' })] }, before = structuredClone(current)
  assert.deepEqual(workerSourceDraft(built, false, current).variables, current.variables)
  const draft = workerSourceDraft(built, false, current, false, false, true)
  assert.equal(draft.variables.length, 3)
  assert.equal(draft.variables[2].value, json.value)
  assert.deepEqual(current, before)
  for (const patch of [{ variables: [row({ ...text, type: 'secret_text' })] }, { bindings: [{ name: 'TEXT', type: 'unknown' }] }, { assetsBinding: 'TEXT' }, { services: [{ name: 'TEXT', service: 'api' }] }, { resources: [{ name: 'TEXT', type: 'd1' }] }]) assert.throws(() => workerSourceDraft(built, false, { ...current, ...patch }, false, false, true))
  assert.deepEqual(current, before)
})

test('Pages variable drafts require source environment and plain text only, keep Secrets and remain unsaved', () => {
  const built = result([text], 'pages'), source = { receipt: built.receipt, environment: 'preview' }
  const env = { variables: [{ ...text, name: 'KEEP', editable: true }, { name: 'SECRET', type: 'secret_text', editable: true }], resources: [], services: [], bindingNames: ['KEEP', 'SECRET'] }
  const draft = createPagesConfigDraft(env), before = structuredClone(draft)
  const merged = pagesVariableSourceDraft(draft, env, source, 'preview', built)
  assert.deepEqual(draft, before)
  assert.equal(merged.variables.length, 3)
  assert.equal(merged.variables[1].action, 'keep')
  assert.deepEqual(pagesConfigChange(merged, 'preview').variables, [{ ...text, action: 'set' }])
  assert.throws(() => pagesVariableSourceDraft(draft, env, source, 'production', built), /环境不一致/)
  assert.throws(() => pagesVariableSourceDraft(draft, { ...env, wranglerManaged: true }, source, 'preview', built), /Wrangler/)
  assert.throws(() => pagesVariableSourceDraft(draft, { ...env, bindingNames: ['TEXT'] }, source, 'preview', built), /冲突/)
  for (const variables of [[text, json], [{ ...text, name: 'SECRET' }]]) {
    const incompatible = result(variables, 'pages')
    assert.throws(() => pagesVariableSourceDraft(draft, env, { receipt: incompatible.receipt, environment: 'preview' }, 'preview', incompatible), /JSON|类型不同/)
    assert.deepEqual(draft, before)
  }
})

test('Worker draft JSON validation respects keep/delete and does not parse or round saved values', () => {
  assert.equal(workerVariableDraftError([row(json), { ...row(json), action: 'delete' }, { ...json, action: 'set' }]), '')
  assert.equal(workerVariableDraftError([{ ...row(json), value: '', action: 'keep' }]), '')
  assert.match(workerVariableDraftError([{ ...json, action: 'set', value: '{' }]), /JSON 无效/)
  assert.match(workerVariableDraftError([{ ...text, action: 'set', value: 'x'.repeat(16385) }]), /16 KiB/)
})
