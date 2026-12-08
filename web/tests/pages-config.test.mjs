import test from 'node:test'
import assert from 'node:assert/strict'
import { createPagesConfigDraft, pagesConfigChange, validatePagesConfigDraft } from '../src/pagesConfig.mjs'

const env = { compatibilityDate: '2026-12-01', compatibilityFlags: ['nodejs_compat'], variables: [
  { name: 'KEEP', type: 'plain_text', value: 'old', editable: true },
  { name: 'SECRET', type: 'secret_text', editable: true },
  { name: 'UNKNOWN', type: 'extension', editable: false },
] }
test('Pages editor sends explicit changes only, including empty values and deletion', () => {
  const draft = createPagesConfigDraft(env)
  assert.equal(draft.variables[1].value, '')
  assert.equal(validatePagesConfigDraft(draft), '未选择配置变更')
  draft.variables[0].action = 'delete'
  draft.variables[1].action = 'set'
  assert.deepEqual(pagesConfigChange(draft, 'preview'), { environment: 'preview', variables: [{ name: 'KEEP', action: 'delete' }, { name: 'SECRET', action: 'set', type: 'secret_text', value: '' }] })
  assert.equal(validatePagesConfigDraft(draft), '')
  assert.equal(env.variables[0].value, 'old')
})
test('Pages editor isolates environment drafts and compatibility changes', () => {
  const production = createPagesConfigDraft(env), preview = createPagesConfigDraft(env)
  preview.editCompatibility = true
  preview.compatibilityFlags = ''
  preview.alwaysUseLatest = true
  assert.deepEqual(pagesConfigChange(preview, 'preview').compatibilityFlags, [])
  assert.equal(production.editCompatibility, false)
  assert.equal(validatePagesConfigDraft(preview), '')
  assert.equal(pagesConfigChange(preview, 'preview').compatibilityDate, undefined)
  preview.alwaysUseLatest = false
  preview.compatibilityDate = '2026-02-30'
  assert.equal(validatePagesConfigDraft(preview), '兼容日期无效')
  preview.compatibilityDate = '2026-12-01'
  preview.compatibilityFlags = 'nodejs_compat, nodejs_compat'
  assert.equal(validatePagesConfigDraft(preview), '兼容标记无效或重复')
})
test('Pages editor protects unknown variables, duplicates and UTF-8 limits', () => {
  const draft = createPagesConfigDraft(env)
  draft.variables[2].action = 'delete'
  assert.match(validatePagesConfigDraft(draft), /不可编辑/)
  draft.variables[2].action = 'keep'
  draft.variables.push({ name: 'KEEP', type: 'plain_text', action: 'set', editable: true, value: '' })
  assert.match(validatePagesConfigDraft(draft), /重复/)
  draft.variables.pop()
  draft.variables[1].action = 'set'
  draft.variables[1].value = '测'.repeat(5462)
  assert.match(validatePagesConfigDraft(draft), /16 KiB/)
})
