import { lstat, readFile, readdir, realpath } from 'node:fs/promises'
import path from 'node:path'

function privatePath(name) {
  return name.split('/').some(part => part === 'node_modules' || part === '.git' || part === '.assetsignore' || part === '.DS_Store' || part === '.npmrc' || part === '.env' || part.startsWith('.env.') || part === '.dev.vars' || part.startsWith('.dev.vars.') || part.startsWith('.cfpanel-') || /^wrangler\.(?:toml|jsonc?)$/.test(part) || /\.(?:pem|key)$/i.test(part))
}

export async function collectAssets(root, createIgnore) {
  const info = await lstat(root)
  if (!info.isDirectory() || info.isSymbolicLink() || await realpath(root) !== root) throw new Error('Assets directory must not be a link')
  const ignore = createIgnore()
  try {
    const file = path.join(root, '.assetsignore'), stat = await lstat(file)
    if (!stat.isFile() || stat.isSymbolicLink() || stat.size > 256 * 1024) throw new Error('Invalid .assetsignore')
    ignore.add(await readFile(file, 'utf8'))
  } catch (error) { if (error.code !== 'ENOENT') throw error }
  const files = []
  let total = 0, visited = 0
  async function walk(directory) {
    for (const name of (await readdir(directory)).sort()) {
      if (++visited > 40000) throw new Error('Assets exceed entry limit')
      const file = path.join(directory, name), relative = path.relative(root, file).split(path.sep).join('/')
      if (privatePath(relative)) continue
      const info = await lstat(file)
      if (info.isSymbolicLink()) throw new Error('Assets must not contain links')
      if (ignore.ignores(relative + (info.isDirectory() ? '/' : ''))) continue
      if (info.isDirectory()) { await walk(file); continue }
      if (!info.isFile()) throw new Error('Assets must contain regular files')
      total += info.size
      if (files.length >= 20000 || total > 64 * 1024 * 1024 || info.size > 25 * 1024 * 1024) throw new Error('Assets exceed size or file limit')
      const content = await readFile(file)
      if (content.length !== info.size) throw new Error('Assets changed during read')
      files.push({ name: relative, content: content.toString('base64') })
    }
  }
  await walk(root)
  if (!files.length) throw new Error('Assets directory is empty after filtering')
  return { files }
}
