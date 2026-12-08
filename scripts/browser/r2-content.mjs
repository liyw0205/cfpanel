export default async function r2Content(browserPage, { baseURL = 'http://127.0.0.1:19409', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext({ acceptDownloads: true })
  const page = await context.newPage(), pageErrors = [], results = []
  const fixture = { fail: false, delay: false, pending: null, exports: [], reads: 0 }
  const entry = { id: 'e'.repeat(24), provider: 'pages', ownership: 'referenced', revision: 1, createdAt: new Date().toISOString(), resource: { type: 'r2_bucket', id: 'site-files', name: 'site-files', jurisdiction: 'eu' } }
  const longKey = '../files/' + '长对象名'.repeat(35) + '/%?#'
  const object = key => ({ key, size: key === 'empty' ? 0 : key === 'large' ? 67108865 : 4, etag: 'abc-2', last_modified: '2026-12-09T12:00:00Z', storage_class: 'Standard', http_metadata: { contentType: 'text/html' }, custom_metadata: { source: 'original' }, ssec: key === 'encrypted' })
  page.setDefaultTimeout(8000)
  page.on('pageerror', error => pageErrors.push(error.message))
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), url = await page.evaluate(raw => { const u = new URL(raw); return { path: u.pathname, query: Object.fromEntries(u.searchParams) } }, request.url())
      if (request.method() !== 'GET') throw Error('R2 browsing attempted mutation')
      let result = {}, status = 200
      if (url.path.endsWith('/managed')) result = { items: [entry] }
      else if (url.path.includes('/r2/')) {
        if (url.query.revision !== '1') throw Error('missing revision')
        fixture.reads++
        if (fixture.delay) { fixture.delay = false; await new Promise(resolve => { fixture.pending = resolve }) }
        if (fixture.fail) { fixture.fail = false; status = 403; result = { error: { code: 'cloudflare_api', message: 'Token 缺少 R2 读取权限' } } }
        else if (url.path.endsWith('/objects')) {
          result = url.query.prefix || url.query.cursor ? { items: [object('empty')], cursor: '' } : { items: [object(longKey), object('binary'), object('encrypted'), object('large')], cursor: 'opaque+/=' }
        } else if (url.path.endsWith('/value')) {
          if (['encrypted', 'large'].includes(url.query.key)) throw Error('read unsupported object')
          result = { object: object(url.query.key), value: { size: url.query.key === 'empty' ? 0 : 4, encoding: url.query.key === 'binary' ? 'base64' : 'utf8', data: url.query.key === 'empty' ? '' : url.query.key === 'binary' ? 'AP8KIA==' : '<script>window.mustNotExecute = true</script>', truncated: false, sha256: 'f'.repeat(64) } }
        } else if (url.path.endsWith('/download') || url.path.endsWith('/export')) {
          fixture.exports.push(url)
          await route.fulfill({ status: 200, contentType: url.path.endsWith('/export') ? 'application/zip' : 'application/octet-stream', body: 'fixture-export-bytes' })
          return
        } else throw Error('unexpected R2 route')
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/ResourceManagerDialog.vue')
        createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'pages', tasks: [] }) }).mount('#app')
      })
      await page.getByRole('button', { name: '管理资源 site-files', exact: true }).click()
      await page.getByRole('button', { name: '浏览 R2 对象', exact: true }).click()
      await page.getByRole('button', { name: `查看对象 ${longKey}`, exact: true }).waitFor()
    }
    const button = name => page.getByRole('button', { name, exact: true })
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); await mount()
      await button(`查看对象 ${longKey}`).click()
      await page.getByText('<script>window.mustNotExecute = true</script>', { exact: true }).waitFor()
      if (await page.evaluate(() => !!window.mustNotExecute)) throw Error('R2 object executed as HTML')
      await page.getByRole('heading', { name: '自定义元数据', exact: true }).waitFor()
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v048-r2-text-${width}.png`, fullPage: true })
      await button('返回对象列表').click()
      await button('查看对象 binary').click(); await page.getByText('AP8KIA==', { exact: true }).waitFor()
      let downloaded = page.waitForEvent('download')
      await button('下载当前对象').click()
      if ((await downloaded).suggestedFilename() !== 'r2-object.bin') throw Error('bad binary filename')
      await button('返回对象列表').click()
      for (const key of ['encrypted', 'large']) {
        if (await button(`下载对象 ${key}`).isEnabled()) throw Error('unsupported download enabled')
        const reads = fixture.reads
        await button(`查看对象 ${key}`).click()
        if (await button('下载当前对象').isEnabled() || await button('重新读取对象').isEnabled() || fixture.reads !== reads) throw Error('unsupported body read')
        await button('返回对象列表').click()
      }
      await button('下一页对象').click(); await button('查看对象 empty').waitFor()
      await button('查看对象 empty').click(); await page.getByText('（空对象）', { exact: true }).waitFor()
      await button('返回对象列表').click()
      await button('上一页对象').click(); await button('查看对象 binary').waitFor()
      await page.getByLabel('对象前缀', { exact: true }).fill('empty')
      await button('筛选对象').click(); await button('查看对象 empty').waitFor()
      if (await button('下一页对象').isEnabled() || await button('上一页对象').isEnabled()) throw Error('filter retained old cursors')
      downloaded = page.waitForEvent('download')
      await button('导出 ZIP').click(); await downloaded
      if (fixture.exports.at(-1).query.prefix !== 'empty') throw Error('export did not use applied prefix')
      fixture.fail = true
      await button('刷新对象列表').click()
      await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(n => n.getAttribute('aria-label') === '刷新对象列表').disabled)
      if (await button('查看对象 empty').count() !== 1) throw Error('failed read removed previous list')
      await page.getByLabel('对象前缀', { exact: true }).fill('')
      await button('筛选对象').click(); await button('查看对象 binary').waitFor()
      fixture.delay = true
      await button('导出 ZIP').click(); await button('取消读取').waitFor()
      if (await button('返回资源管理').isEnabled()) throw Error('navigation permitted during export')
      await button('取消读取').click()
      fixture.pending?.(); fixture.pending = null
      await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(n => n.textContent.includes('返回资源管理')).disabled)
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(n => n.scrollWidth <= n.clientWidth && n.getBoundingClientRect().left >= 0 && n.getBoundingClientRect().right <= innerWidth))
      if (!fits) throw Error('R2 dialog overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v048-r2-list-${width}.png`, fullPage: true })
      await button('返回资源管理').click(); await button('浏览 R2 对象').waitFor()
      results.push({ width, fits, binaryDownload: true, metadata: true, emptyObject: true, unsupportedMetadata: true, filterPagination: true, exportPrefix: true, failureKeepsList: true, cancellation: true })
    }
    if (pageErrors.length) throw Error(JSON.stringify(pageErrors))
    return { results, pageErrors, reads: fixture.reads }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}`) }
  finally { fixture.pending?.(); await context.close() }
}
