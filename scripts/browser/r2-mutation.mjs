export default async function r2Mutation(browserPage, { baseURL = 'http://127.0.0.1:19429', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage(), results = [], errors = []
  let entry, mode = 'complete', submissions = 0, resolves = 0, reads = 0, lastRequest
  const id = 'e'.repeat(24), hash = 'a'.repeat(64), objectKey = '../files/' + '长对象名'.repeat(25) + '/%?#'
  const object = { key: objectKey, size: 3, etag: 'etag', last_modified: '2026-12-09T12:00:00Z', storage_class: 'Standard', http_metadata: { contentType: 'text/plain' } }
  const target = key => ({ key, exists: true, size: 3, sha256: hash, metadataSha256: hash, beforeSha256: hash, stage: 'pending' })
  const button = name => page.getByRole('button', { name, exact: true })
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  async function body(request) {
    if (!request.headers()['content-type'].startsWith('multipart/')) return request.postDataJSON()
    return page.evaluate(async ({ text, contentType }) => JSON.parse((await new Response(text, { headers: { 'Content-Type': contentType } }).formData()).get('request')), { text: request.postData(), contentType: request.headers()['content-type'] })
  }
  async function choose(name = 'object.bin') {
    await page.locator('input[type=file]').evaluate((input, name) => {
      const transfer = new DataTransfer(); transfer.items.add(new File(['raw'], name)); input.files = transfer.files; input.dispatchEvent(new Event('change', { bubbles: true }))
    }, name)
  }
  async function confirm(action) {
    await button('预览对象变更').click()
    await page.getByLabel('确认 R2 存储桶', { exact: true }).fill('site-files')
    await page.getByRole('checkbox', { name: '确认数据变更，已暂停其他写入方；配置备份不能恢复对象数据', exact: true }).check()
    if (action !== 'delete') {
      if (await button(action === 'resume' ? '继续未提交对象' : action === 'import' ? '确认导入对象' : '确认上传对象').isEnabled()) throw Error('overwrite confirmation missing')
      await page.getByRole('checkbox', { name: '允许覆盖已有对象的正文、HTTP 元数据及存储类型', exact: true }).check()
    }
  }
  async function idle() { await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(n => n.textContent.includes('返回资源管理'))?.disabled) }
  async function fits() { return page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(n => n.scrollWidth <= n.clientWidth && n.getBoundingClientRect().left >= 0 && n.getBoundingClientRect().right <= innerWidth)) }
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('?')[0]
      let value = {}, status = 200
      if (path.endsWith('/managed')) value = { items: [entry] }
      else if (path.endsWith('/objects')) { reads++; value = { items: [object], cursor: '' } }
      else if (path.endsWith('/value')) value = { object, value: { size: 3, data: 'raw', encoding: 'utf8', sha256: hash } }
      else if (path.endsWith('/preview')) {
        const r = await body(request)
        if (r.revision !== entry.revision) throw Error('stale preview revision')
        const targets = entry.r2Intent?.targets || [target(r.mode === 'import' ? objectKey : r.key)]
        value = { fingerprint: hash, requestSha256: hash, targets, current: targets.map(() => ({ exists: true, size: 3 })), overwrite: 1, bytes: 3, remaining: 1 }
      } else if (path.endsWith('/apply') || path.endsWith('/resolve')) {
        const resolving = path.endsWith('/resolve'), r = await body(request)
        lastRequest = r
        if (!request.headers()['idempotency-key'] || r.revision !== entry.revision || r.confirmName !== entry.resource.name) throw Error('missing identity/confirmation')
        if (!resolving && (!r.confirmImpact || r.fingerprint !== hash || r.mode !== 'delete' && !r.confirmOverwrite)) throw Error('missing mutation confirmation')
        if (resolving) resolves++; else submissions++
        if (mode === 'fail') { status = 503; value = { error: { message: 'fixture upload failure' } }; mode = 'complete' }
        else {
          entry.revision++
          if (mode === 'unknown') entry.r2Intent = { taskId: 'operation', mode: r.mode, requestSha256: hash, createdAt: new Date().toISOString(), targets: [{ ...target(objectKey), stage: 'submitting' }, target('remaining')] }
          else if (mode === 'continue') entry.r2Intent.targets[0].stage = 'verified'
          else delete entry.r2Intent
          const task = { taskId: `task-${submissions}-${resolves}`, kind: `apps.resources.r2.${resolving ? 'resolve' : r.mode}`, targetId: 'account:legacy', startedAt: new Date().toISOString(), state: mode === 'unknown' ? 'failed' : 'succeeded', result: { entryId: id, ...(mode === 'unknown' ? { verifyRequired: true } : mode === 'continue' ? { canContinue: true, verifyRequired: true } : r.acceptUnchecked ? { acceptedUnchecked: true } : { r2Verified: true }) } }
          await page.evaluate(task => { window.r2Tasks.value = [task] }, task)
          value = { ...task, state: 'queued', result: undefined }
        }
      } else if (path.includes('/r2/')) throw Error('unexpected R2 route ' + path)
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/ResourceManagerDialog.vue')
        window.r2Tasks = ref([])
        createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'pages', tasks: window.r2Tasks.value }) }).mount('#app')
      })
      await button('管理资源 site-files').click(); await button('浏览 R2 对象').click()
      await button(`查看对象 ${objectKey}`).waitFor()
    }
    for (const width of [1280, 390]) {
      entry = { id, provider: 'pages', ownership: 'referenced', revision: 1, createdAt: new Date().toISOString(), resource: { type: 'r2_bucket', id: 'site-files', name: 'site-files', jurisdiction: 'eu' } }
      mode = 'complete'
      await page.setViewportSize({ width, height: 900 }); await mount()
      await button('上传对象').click(); await choose()
      await page.getByLabel('R2 对象名称', { exact: true }).fill(objectKey)
      await confirm('write')
      if (!(await fits())) throw Error('upload form overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v049-r2-write-${width}.png`, fullPage: true })
      mode = 'fail'; await button('确认上传对象').click(); await idle()
      if (await page.getByLabel('R2 对象名称', { exact: true }).inputValue() !== objectKey || !(await button('确认上传对象').isEnabled())) throw Error('failed upload lost draft')
      await page.getByText('object.bin', { exact: true }).waitFor()
      const beforeReads = reads
      await button('确认上传对象').click(); await button(`查看对象 ${objectKey}`).waitFor(); await idle()
      if (reads <= beforeReads) throw Error('successful upload did not refresh objects')
      await button(`查看对象 ${objectKey}`).click(); await button('覆盖对象').click()
      if (await page.getByLabel('R2 对象名称', { exact: true }).inputValue() !== objectKey || !((await page.getByLabel('R2 HTTP 元数据', { exact: true }).inputValue()).includes('text/plain'))) throw Error('overwrite lost object metadata')
      await button('返回对象').click(); await button('删除对象').click(); await confirm('delete')
      await button('确认删除对象').click(); await button(`查看对象 ${objectKey}`).waitFor()
      if (lastRequest.mode !== 'delete') throw Error('wrong delete request')
      await button('导入 ZIP').click(); await choose('data.zip'); await confirm('import')
      mode = 'unknown'; await button('确认导入对象').click(); await button('只读核验对象变更').waitFor(); await idle()
      if (await button('预览对象变更').count()) throw Error('unknown submission allowed replay')
      await button('返回对象').click(); await button('查看操作进度').waitFor()
      if (await button('上传对象').isEnabled() || await button('导出 ZIP').isEnabled()) throw Error('pending operation did not block mutation/export')
      await button('返回资源管理').click(); await button('浏览 R2 对象').click(); await button('只读核验对象变更').waitFor()
      if (!(await fits())) throw Error('intent table overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v049-r2-pending-${width}.png`, fullPage: true })
      await page.getByLabel('确认 R2 存储桶', { exact: true }).fill('site-files')
      const beforeSubmissions = submissions
      mode = 'continue'; await button('只读核验对象变更').click(); await button('选择 R2 导出 ZIP').waitFor()
      if (submissions !== beforeSubmissions) throw Error('verification reuploaded objects')
      await choose('data.zip'); await confirm('resume')
      mode = 'complete'; await button('继续未提交对象').click(); await button(`查看对象 ${objectKey}`).waitFor()
      if (lastRequest.operationId !== 'operation') throw Error('continuation not tied to original operation')
      await button('上传对象').click(); await choose('new.bin')
      await page.evaluate(() => { window.r2Tasks.value = JSON.parse(JSON.stringify(window.r2Tasks.value)) })
      await page.getByText('new.bin', { exact: true }).waitFor()
      results.push({ width, fits: true, failurePreservesFile: true, earlyTaskResult: true, autoRefresh: true, overwriteMetadata: true, delete: true, importResume: true, unknownNoReplay: true, historicalTaskKeepsDraft: true })
    }
    if (errors.length) throw Error(errors.join('\n'))
    return { results, submissions, resolves, reads }
  } catch (error) { throw Error(`${error.message}\n${await page.locator('body').innerText()}\n${errors.join('\n')}`) }
  finally { await context.close() }
}
