import test from 'node:test'
import assert from 'node:assert/strict'
import { pagesBuildChange, validatePagesBuildDraft, pagesDeploymentActive } from '../src/pagesBuild.mjs'

test('Pages build draft sends only edited settings, including empty command and disabled caching', () => {
  const original = { command: 'npm run build', root: '/', output: 'dist', caching: true }
  const draft = { ...original }
  assert.equal(validatePagesBuildDraft(draft, original), '未选择构建变更')
  draft.command = ''; draft.caching = false
  assert.deepEqual(pagesBuildChange(draft, original), { environment: 'production', build: { command: '', caching: false } })
  assert.equal(validatePagesBuildDraft(draft, original), '')
  assert.equal(original.command, 'npm run build')
})
test('Pages build draft validates repository paths and UTF-8 command size', () => {
  const original = { command: 'build', root: '/', output: 'dist' }
  const draft = { ...original, output: '../private' }
  assert.match(validatePagesBuildDraft(draft, original), /仓库/)
  draft.output = 'out'; draft.command = '测'.repeat(1366)
  assert.match(validatePagesBuildDraft(draft, original), /4 KiB/)
  draft.command = 'npm run build'; draft.root = 'apps/site'
  assert.equal(validatePagesBuildDraft(draft, original), '')
})
test('Pages deployment polling continues through successful build and stops at deployment terminal state', () => {
  for (const status of ['active', 'idle', 'success']) assert.equal(pagesDeploymentActive({ latest_stage: { name: 'build', status } }), true)
  assert.equal(pagesDeploymentActive({ latest_stage: { name: 'deploy', status: 'success' } }), false)
  for (const status of ['failure', 'canceled']) assert.equal(pagesDeploymentActive({ latest_stage: { name: 'build', status } }), false)
})
