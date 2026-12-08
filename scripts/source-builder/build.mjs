import { spawn } from 'node:child_process'
import { lstat, mkdir, readFile, readdir, realpath, unlink, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { collectAssets } from './assets.mjs'

const tools = path.dirname(fileURLToPath(import.meta.url))
const wrangler = path.join(tools, 'node_modules/wrangler/bin/wrangler.js')

function run(command, args, cwd, input, env) {
  return new Promise((resolve, reject) => {
    const process = spawn(command, args, { cwd, env, stdio: [input ? 'pipe' : 'ignore', 'pipe', 'pipe'] })
    process.stdout.pipe(globalThis.process.stderr, { end: false })
    process.stderr.pipe(globalThis.process.stderr, { end: false })
    process.on('error', reject)
    process.on('close', code => code === 0 ? resolve() : reject(new Error(`${command} exited ${code}`)))
    if (input) input.pipe(process.stdin)
  })
}
function confined(root, name) {
  const resolved = path.resolve(root, name)
  if (resolved !== root && !resolved.startsWith(root + path.sep)) throw new Error('Path escapes build root')
  return resolved
}
async function realDirectory(root) {
  const info = await lstat(root)
  if (!info.isDirectory() || info.isSymbolicLink() || await realpath(root) !== root) throw new Error('Build directory must not be a link')
}
async function exists(name) {
  try { await lstat(name); return true } catch (error) { if (error.code === 'ENOENT') return false; throw error }
}
async function collect(root, worker = false) {
  await realDirectory(root)
  const files = []
  let total = 0, directories = 0
  async function walk(directory) {
    if (++directories > 20000) throw new Error('Artifact exceeds directory limit')
    for (const name of (await readdir(directory)).sort()) {
      const filename = path.join(directory, name), info = await lstat(filename)
      if (info.isSymbolicLink()) throw new Error('Artifact must not contain links')
      if (info.isDirectory()) { await walk(filename); continue }
      if (!info.isFile()) throw new Error('Artifact must contain regular files')
      const relative = path.relative(root, filename).split(path.sep).join('/')
      if (worker && relative.endsWith('.map')) continue
      total += info.size
      if (files.length >= (worker ? 128 : 20000) || total > (worker ? 16 : 64) * 1024 * 1024 || !worker && info.size > 25 * 1024 * 1024) throw new Error('Artifact exceeds size or file limit')
      const content = await readFile(filename)
      if (content.length !== info.size) throw new Error('Artifact changed during read')
      const item = { name: relative, content: content.toString('base64') }
      if (worker) item.type = /\.(?:m?js)$/.test(relative) ? 'esm' : relative.endsWith('.wasm') ? 'wasm' : /\.(?:txt|html|css)$/.test(relative) ? 'text' : 'data'
      files.push(item)
    }
  }
  await walk(root)
  return files
}

export async function build(work, request, execute = run, cli = wrangler, createIgnore) {
  const { params, config } = request
  const buildEnv = { ...process.env, ...Object.fromEntries((request.secrets || []).map(secret => [secret.name, secret.value])) }
  const root = confined(path.join(work, 'source'), params.root)
  await realDirectory(root)
  await mkdir(path.join(work, 'home'), { recursive: true })
  if (params.install) await execute('npm', ['ci', '--ignore-scripts', '--no-audit', '--no-fund'], root, undefined, buildEnv)
  if (params.command) await execute('/bin/sh', ['-eu', '-c', params.command], root, undefined, buildEnv)
  await realDirectory(root)
  const flags = params.compatibilityFlags.flatMap(flag => ['--compatibility-flag', flag])
  if (params.target === 'workers') {
    const configPath = confined(root, path.join(path.dirname(params.config || 'wrangler.json'), '.cfpanel-build.json'))
    const buildConfig = { ...config, main: params.entry, compatibility_date: params.compatibilityDate, compatibility_flags: params.compatibilityFlags }
    delete buildConfig.assets
    buildConfig.env = Object.fromEntries(Object.entries(config.env || {}).map(([name, value]) => { const env = { ...value }; delete env.assets; return [name, env] }))
    if (params.environment) buildConfig.env = { ...buildConfig.env, [params.environment]: { ...buildConfig.env?.[params.environment], main: params.entry, compatibility_date: params.compatibilityDate, compatibility_flags: params.compatibilityFlags } }
    let assets
    if (params.assets) {
      const directory = confined(root, path.join(path.dirname(params.config || 'wrangler.json'), params.assets.directory))
      const artifact = await collectAssets(directory, createIgnore || (await import('ignore')).default)
      assets = { artifact, binding: params.assets.binding, config: params.assets.config }
      const settings = { directory: params.assets.directory, ...params.assets.config, ...(params.assets.binding ? { binding: params.assets.binding } : {}) }
      if (params.environment) buildConfig.env[params.environment].assets = settings
      else buildConfig.assets = settings
    }
    await writeFile(configPath, JSON.stringify(buildConfig))
    const out = path.join(work, 'worker-output'), meta = path.join(work, 'worker-meta.json')
    const args = [cli, 'deploy', '--dry-run', '--config', configPath, '--outdir', out, '--metafile', meta]
    if (params.environment) args.push('--env', params.environment)
    await execute('node', args, root)
    const modules = await collect(out, true)
    const metadata = JSON.parse(await readFile(meta, 'utf8'))
    const entries = Object.entries(metadata.outputs || {}).filter(([, value]) => value.entryPoint).map(([name]) => path.relative(out, path.resolve(root, name)).split(path.sep).join('/'))
    if (entries.length !== 1 || !modules.some(module => module.name === entries[0] && module.type === 'esm')) throw new Error('Wrangler output has no unique ES Module entry')
    return { bundle: { mainModule: entries[0], modules }, ...(assets ? { assets } : {}) }
  }
  const output = confined(root, params.output)
  await realDirectory(output)
  const functions = path.join(root, 'functions')
  if (await exists(functions) || await exists(path.join(output, '_worker.js'))) {
    const compiled = path.join(work, 'pages-worker')
    await execute('node', [cli, 'pages', 'functions', 'build', functions, '--outdir', compiled, '--build-output-directory', output, '--output-routes-path', path.join(output, '_routes.json'), '--compatibility-date', params.compatibilityDate, ...flags], root)
    const modules = await collect(compiled, true)
    if (!modules.some(module => module.name === 'index.js')) throw new Error('Pages Functions output is missing index.js')
    const files = (await collect(output)).filter(file => file.name !== '_worker.js' && !file.name.startsWith('_worker.js/'))
    for (const module of modules) files.push({ name: `_worker.js/${module.name}`, content: module.content })
    return { artifact: { files } }
  }
  return { artifact: { files: await collect(output) } }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    await run('tar', ['-xf', '-', '-C', '/work'], '/work', process.stdin)
    setTimeout(() => process.exit(124), 10 * 60 * 1000).unref()
    const request = JSON.parse(await readFile('/work/request.json', 'utf8'))
    await unlink('/work/request.json')
    const result = await build('/work', request)
    process.stdout.write(JSON.stringify(result))
  } catch (error) {
    process.stderr.write(`CFPanel build failed: ${error.message}\n`)
    process.exitCode = 1
  }
}
