import { test } from 'node:test'
import assert from 'node:assert/strict'
import { validatePagesFiles } from '../src/pagesArtifact.mjs'

const file = name => ({ name, content: Buffer.from('fixture').toString('base64') })
test('Pages accepts nested static assets and well-known endpoints', () => {
  assert.equal(validatePagesFiles(['index.html', 'assets/app.js', 'assets/a.png', '_headers', '_redirects', '.well-known/security.txt'].map(file)), '')
})
test('Pages rejects source, functions and invalid paths without discarding an existing artifact', () => {
  for (const name of ['../x', '/x', 'a\\b', 'a:foo', '.env', '.git/config', 'node_modules/a.js', 'functions/index.js', '_worker.js', '_routes.json', 'package.json', 'wrangler.toml', 'src/a.ts', 'a.vue']) assert.notEqual(validatePagesFiles([file(name)]), '', name)
  assert.notEqual(validatePagesFiles([file('assets'), file('assets/a.js')]), '')
  assert.notEqual(validatePagesFiles([file('index.html'), file('index.html')]), '')
})
