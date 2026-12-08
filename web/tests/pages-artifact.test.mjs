import { test } from 'node:test'
import assert from 'node:assert/strict'
import { pagesFileKind, pagesHasFunctions, validatePagesFiles, validatePagesRoutes } from '../src/pagesArtifact.mjs'

const file = name => ({ name, content: Buffer.from('fixture').toString('base64') })
test('Pages accepts nested static assets and well-known endpoints', () => {
  assert.equal(validatePagesFiles(['index.html', 'assets/app.js', 'assets/a.png', '_headers', '_redirects', '.well-known/security.txt'].map(file)), '')
})
test('Pages rejects source, functions and invalid paths without discarding an existing artifact', () => {
  for (const name of ['../x', '/x', 'a\\b', 'a:foo', '.env', '.git/config', 'node_modules/a.js', 'functions/index.js', '_worker.ts', '_routes.json', 'package.json', 'wrangler.toml', 'src/a.ts', 'a.vue']) assert.notEqual(validatePagesFiles([file(name)]), '', name)
  assert.notEqual(validatePagesFiles([file('assets'), file('assets/a.js')]), '')
  assert.notEqual(validatePagesFiles([file('index.html'), file('index.html')]), '')
})
test('Pages compiled Functions accept single entry and complete module directories', () => {
  const routes = { name: '_routes.json', content: Buffer.from(JSON.stringify({ version: 1, include: ['/*'], exclude: ['/assets/*'] })).toString('base64') }
  for (const names of [['_worker.js'], ['index.html', '_worker.js/index.js', '_worker.js/lib/a.mjs', '_worker.js/a.wasm', '_worker.js/config.json', '_worker.js/raw.bin']]) {
    const files = [...names.map(file), routes]
    assert.equal(validatePagesFiles(files), '')
    assert.equal(pagesHasFunctions(files), true)
  }
  assert.equal(pagesHasFunctions([file('index.html')]), false)
  assert.equal(pagesFileKind('_worker.js/lib/a.mjs'), 'Functions')
  assert.equal(pagesFileKind('_routes.json'), '函数路由')
})
test('Pages reject incomplete Functions without leaking server files into static uploads', () => {
  for (const names of [['_worker.js/lib.js'], ['nested/_worker.js'], ['_worker.bundle'], ['_worker.js', '_worker.js/index.js'], ['_worker.js/index.js', '_worker.js/dependency.xyz'], ['_worker.js/index.js', '_worker.js/a.ts'], ['_worker.js/index.js', '_worker.js/metadata'], ['nested/_routes.json']]) assert.notEqual(validatePagesFiles(names.map(file)), '', names.join(','))
  for (const content of ['', Buffer.from(' \n').toString('base64'), Buffer.from([255]).toString('base64')]) assert.notEqual(validatePagesFiles([{ name: '_worker.js', content }]), '')
})
test('Pages routes match Wrangler rules and preserve include/exclude precedence', () => {
  assert.equal(validatePagesRoutes({ version: 1, include: ['/api/*'], exclude: ['/api/private/*'] }), '')
  for (const routes of [null, {}, { version: 2, include: ['/*'], exclude: [] }, { version: 1, include: [], exclude: [] }, { version: 1, include: ['/*'], exclude: null }, { version: 1, include: [5], exclude: [] }, { version: 1, include: ['api'], exclude: [] }, { version: 1, include: ['/api/*', '/api/a'], exclude: [] }, { version: 1, include: ['/*'], exclude: ['/assets/*', '/assets/a'] }, { version: 1, include: Array(101).fill('/a'), exclude: [] }, { version: 1, include: ['/' + '\u{1f600}'.repeat(50)], exclude: [] }]) assert.notEqual(validatePagesRoutes(routes), '')
  assert.notEqual(validatePagesFiles([file('_worker.js'), file('_routes.json')]), '')
})
