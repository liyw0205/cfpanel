import test from 'node:test'
import assert from 'node:assert/strict'
import { mkdtemp, mkdir, readFile, writeFile, rm, symlink } from 'node:fs/promises'
import os from 'node:os'
import path from 'node:path'
import { build } from '../../scripts/source-builder/build.mjs'

const defaults = { target: 'workers', root: '.', config: 'wrangler.toml', entry: 'src/index.ts', command: 'npm run build', install: true, environment: '', output: 'dist', compatibilityDate: '2026-01-01', compatibilityFlags: ['nodejs_compat'] }
async function workspace(t) {
  const work = await mkdtemp(path.join(os.tmpdir(), 'cfpanel-builder-'))
  t.after(() => rm(work, { recursive: true, force: true }))
  await mkdir(path.join(work, 'source'), { recursive: true })
  return work
}
test('Worker uses npm lock, custom build once and Wrangler dry-run with explicit entry', async t => {
  const work = await workspace(t), calls = []
  const execute = async (command, args, cwd) => {
    calls.push({ command, args, cwd })
    if (command !== 'node') return
    const out = args[args.indexOf('--outdir') + 1], meta = args[args.indexOf('--metafile') + 1]
    await mkdir(out)
    await writeFile(path.join(out, 'index.js'), 'export default {}')
    await writeFile(path.join(out, 'data.wasm'), Buffer.from([0, 97, 115, 109]))
    await writeFile(meta, JSON.stringify({ outputs: { [path.join(out, 'index.js')]: { entryPoint: 'src/index.ts' } } }))
  }
  const result = await build(work, { params: defaults, config: { main: 'src/index.ts', kv_namespaces: [{ binding: 'KV', id: 'existing' }] } }, execute, '/trusted/wrangler.js')
  assert.equal(calls.length, 3)
  assert.deepEqual(calls[0].args, ['ci', '--ignore-scripts', '--no-audit', '--no-fund'])
  assert.deepEqual(calls[1].args, ['-eu', '-c', 'npm run build'])
  assert.ok(calls[2].args.includes('--dry-run'))
  assert.equal(result.bundle.mainModule, 'index.js')
  assert.equal(result.bundle.modules.find(file => file.name === 'data.wasm').type, 'wasm')
  assert.ok(calls.every(call => call.cwd === path.join(work, 'source')))
})
test('Static Pages collects the actual output without cloud deployment', async t => {
  const work = await workspace(t)
  const result = await build(work, { params: { ...defaults, target: 'pages', install: false }, config: {} }, async (command, args, cwd) => {
    assert.equal(command, '/bin/sh')
    await mkdir(path.join(cwd, 'dist')); await writeFile(path.join(cwd, 'dist/index.html'), '<h1>built</h1>')
  })
  assert.equal(result.artifact.files.length, 1)
  assert.equal(result.artifact.files[0].name, 'index.html')
})
test('Pages Functions compiled modules and routes are retained in the complete artifact', async t => {
  const work = await workspace(t)
  await mkdir(path.join(work, 'source/functions'))
  const result = await build(work, { params: { ...defaults, target: 'pages', install: false }, config: {} }, async (command, args, cwd) => {
    if (command === '/bin/sh') { await mkdir(path.join(cwd, 'dist')); await writeFile(path.join(cwd, 'dist/index.html'), '<h1>built</h1>'); return }
    assert.deepEqual(args.slice(1, 4), ['pages', 'functions', 'build'])
    assert.ok(args.includes('--compatibility-flag'))
    const out = args[args.indexOf('--outdir') + 1]; await mkdir(out)
    await writeFile(path.join(out, 'index.js'), 'export default {}')
    await writeFile(path.join(out, 'data.wasm'), Buffer.from([0, 97, 115, 109]))
    await writeFile(args[args.indexOf('--output-routes-path') + 1], '{"version":1,"include":["/*"],"exclude":[]}')
  })
  assert.deepEqual(result.artifact.files.map(file => file.name).sort(), ['_routes.json', '_worker.js/data.wasm', '_worker.js/index.js', 'index.html'])
})
test('Compiler failure never yields an artifact', async t => {
  const work = await workspace(t)
  await assert.rejects(build(work, { params: defaults, config: {} }, async () => { throw new Error('compiler failed') }), /compiler failed/)
})
test('Task secrets reach only install and custom build, not Wrangler or the parent environment', async t => {
  const work = await workspace(t), calls = [], secret = 'fixture-private-registry-key'
  const execute = async (command, args, cwd, input, env) => {
    calls.push({ command, env })
    if (command !== 'node') return
    const out = args[args.indexOf('--outdir') + 1], meta = args[args.indexOf('--metafile') + 1]
    await mkdir(out); await writeFile(path.join(out, 'index.js'), 'export default {}')
    await writeFile(meta, JSON.stringify({ outputs: { [path.join(out, 'index.js')]: { entryPoint: 'src/index.ts' } } }))
  }
  await build(work, { params: defaults, config: {}, secrets: [{ name: 'PRIVATE_REGISTRY_KEY', value: secret }] }, execute)
  assert.equal(calls[0].env.PRIVATE_REGISTRY_KEY, secret)
  assert.equal(calls[1].env.PRIVATE_REGISTRY_KEY, secret)
  assert.equal(calls[2].env, undefined)
  assert.notEqual(process.env.PRIVATE_REGISTRY_KEY, secret)
  assert.ok(!(await readFile(path.join(work, 'source/.cfpanel-build.json'), 'utf8')).includes(secret))
})
test('Artifact symlinks and escaping output directories are rejected', async t => {
  const work = await workspace(t)
  await mkdir(path.join(work, 'source/dist')); await symlink('/etc/passwd', path.join(work, 'source/dist/leak'))
  await assert.rejects(build(work, { params: { ...defaults, target: 'pages', install: false, command: '' }, config: {} }), /links/)
  await assert.rejects(build(work, { params: { ...defaults, target: 'pages', install: false, command: '', output: '../outside' }, config: {} }), /escapes/)
})
test('Real custom build subprocess receives task secrets without modifying the parent environment', async t => {
  const work = await workspace(t)
  const params = { ...defaults, target: 'pages', install: false, command: 'test "$PRIVATE_REGISTRY_KEY" = "fixture-subprocess-key"; mkdir dist; printf "safe output" > dist/index.html' }
  const result = await build(work, { params, config: {}, secrets: [{ name: 'PRIVATE_REGISTRY_KEY', value: 'fixture-subprocess-key' }] })
  assert.equal(Buffer.from(result.artifact.files[0].content, 'base64').toString(), 'safe output')
  assert.notEqual(process.env.PRIVATE_REGISTRY_KEY, 'fixture-subprocess-key')
})
