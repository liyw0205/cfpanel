import test from 'node:test'
import assert from 'node:assert/strict'
import { encodeBytes } from '../src/workerBundle.mjs'
import { workerVersionDraft } from '../src/workerVersionDraft.mjs'

const encoded = text => encodeBytes(new TextEncoder().encode(text))
const bundle = { mainModule: 'src/worker.mjs', modules: [{ name: 'src/worker.mjs', type: 'esm', content: encoded('export default {}') }, { name: 'data.bin', type: 'data', content: 'AP+A' }] }
const map = { name: 'src/worker.mjs.map', type: 'sourcemap', content: encoded('{"version":3,"sources":["worker.ts"],"mappings":""}') }
const editor = { versioned: true, versionId: '11111111-1111-4111-8111-111111111111', versionNumber: 3, sourceMaps: [map] }

test('fixed edit keeps maps by omission and explicitly pins the base', () => {
  assert.deepEqual(workerVersionDraft(editor, bundle, 'keep', [], false), { baseVersionId: editor.versionId })
  assert.deepEqual(workerVersionDraft({ ...editor, sourceMaps: [] }, bundle, 'keep', [], true), { baseVersionId: editor.versionId })
})
test('changed code requires explicit replacement or removal of old maps', () => {
  assert.throws(() => workerVersionDraft(editor, bundle, 'keep', [], true), /替换或移除/)
  assert.deepEqual(workerVersionDraft(editor, bundle, 'remove', [], true), { baseVersionId: editor.versionId, sourceMaps: [] })
  assert.deepEqual(workerVersionDraft(editor, bundle, 'replace', [map], true), { baseVersionId: editor.versionId, sourceMaps: [map] })
  assert.throws(() => workerVersionDraft(editor, bundle, 'replace', [], true), /请选择/)
})
test('legacy editor never receives a version payload', () => {
  const legacy = { ...editor, versioned: false }
  assert.deepEqual(workerVersionDraft(legacy, bundle, 'keep', [], true), {})
  assert.throws(() => workerVersionDraft(legacy, bundle, 'remove', [], true), /固定版本/)
})
test('fixed editor rejects missing and alias version evidence', () => {
  for (const change of [{ versionId: 'latest' }, { versionNumber: 0 }, { versionNumber: undefined }]) assert.throws(() => workerVersionDraft({ ...editor, ...change }, bundle, 'keep', [], false), /信息无效/)
})
test('replacement maps validate UTF-8 JSON type and paths against code', () => {
  for (const change of [{ type: 'text' }, { content: encoded('[]') }, { content: encoded('null') }, { content: encoded('{') }, { content: '/w==' }, { name: '../bad.map' }, { name: bundle.mainModule }, { name: 'src' }]) assert.throws(() => workerVersionDraft(editor, bundle, 'replace', [{ ...map, ...change }], false))
  assert.throws(() => workerVersionDraft(editor, bundle, 'replace', [map, map], false), /重复/)
})
test('maps and code share one module count and size limit', () => {
  const many = Array.from({ length: 128 }, (_, index) => ({ ...map, name: `maps/${index}.map` }))
  assert.throws(() => workerVersionDraft(editor, bundle, 'replace', many, false), /128/)
  const large = { ...map, content: encoded(JSON.stringify({ sourcesContent: ['x'.repeat(16 * 1024 * 1024)] })) }
  assert.throws(() => workerVersionDraft(editor, bundle, 'replace', [large], false), /16 MiB/)
})
test('draft serialization does not mutate or copy private editor state', () => {
  const before = JSON.stringify({ editor, bundle, map })
  const result = workerVersionDraft({ ...editor, secret: 'fixture-private', source: 'private code' }, bundle, 'replace', [map], false)
  assert.equal(JSON.stringify({ editor, bundle, map }), before)
  assert.notEqual(result.sourceMaps[0], map)
  assert.deepEqual(Object.keys(result).sort(), ['baseVersionId', 'sourceMaps'])
  assert.equal(JSON.stringify(result).includes('fixture-private'), false)
})
