import test from 'node:test'
import assert from 'node:assert/strict'
import { validateWorkerAssetFiles, validateWorkerAssets } from '../src/workerAssets.mjs'

const file = name => ({ name, content: Buffer.from('hello').toString('base64') })
const fixture = () => ({ artifact: { files: [file('index.html'), file('assets/app.js')] }, binding: 'ASSETS', config: { html_handling: 'auto-trailing-slash', not_found_handling: 'single-page-application', run_worker_first: false } })

test('Worker assets validate independent static files and optional binding', () => {
  assert.equal(validateWorkerAssets(fixture()), '')
  const value = fixture()
  value.binding = ''
  value.config.run_worker_first = true
  assert.equal(validateWorkerAssets(value), '')
  assert.equal(validateWorkerAssets(undefined), '')
  assert.notEqual(validateWorkerAssetFiles([]), '')
})

test('Worker assets reject server code, unsafe paths and invalid routing', () => {
  for (const name of ['_worker.js', '_worker.js/index.js', '_routes.json', '_headers', '_redirects', 'functions/index.js', 'wrangler.json', '.env', '../secret', 'node_modules/pkg.js']) assert.notEqual(validateWorkerAssetFiles([file(name)]), '', name)
  for (const key of ['html_handling', 'not_found_handling', 'run_worker_first']) {
    const value = fixture()
    value.config[key] = 'invalid'
    assert.notEqual(validateWorkerAssets(value), '', key)
  }
  const value = fixture()
  value.binding = 'invalid binding'
  assert.notEqual(validateWorkerAssets(value), '')
})
