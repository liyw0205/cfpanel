export default async function kvMutation(browserPage, { baseURL = 'http://127.0.0.1:19359', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage(), errors = [], results = []
  const fixture = { mode: 'normal', tasks: 0, writes: 0, failPreview: false, previews: [], requests: [] }
  const entry = { id: 'e'.repeat(24), provider: 'pages', ownership: 'referenced', revision: 1, createdAt: new Date().toISOString(), resource: { type: 'kv_namespace', id: 'a'.repeat(32), name: 'site-data' } }
  const key = '../config/' + '长键'.repeat(24) + '/%?'
  page.setDefaultTimeout(8000); page.on('pageerror', error => errors.push(error.message))
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), url = await page.evaluate(raw => { const u = new URL(raw); return { path: u.pathname, query: Object.fromEntries(u.searchParams) } }, request.url())
      let result = {}, status = 200
      const body = () => {
        const raw = request.postData() || '{}'
        if (request.headers()['content-type']?.includes('multipart/form-data')) return JSON.parse(raw.match(/name="request"\r\n\r\n([^\r]+)/)[1])
        return JSON.parse(raw)
      }
      if (url.path.endsWith('/managed')) result = { items: [entry] }
      else if (url.path.endsWith('/kv/keys')) result = { items: [{ name: key }], cursor: '' }
      else if (url.path.endsWith('/kv/value')) result = { size: 70000, encoding: 'utf8', data: 'truncated preview', truncated: true, sha256: 'f'.repeat(64) }
      else if (url.path.endsWith('/kv/edit')) result = { key, encoding: 'utf8', data: 'complete fixture value', metadataJSON: '{"large":9007199254740993}' }
      else if (url.path.endsWith('/kv/preview')) {
        const input = body(); fixture.previews.push(input)
        if (fixture.failPreview) { fixture.failPreview = false; status = 403; result = { error: { code: 'cloudflare_api', message: 'KV 权限不足' } } }
        else {
          const names = input.mode === 'import' ? [key, 'new-imported'] : input.keys || input.values.map(value => value.key)
          result = { fingerprint: 'a'.repeat(64), requestSha256: 'b'.repeat(64), targets: names.map(key => ({ key, exists: input.mode !== 'delete', size: input.mode === 'delete' ? 0 : 22 })), current: names.map(key => ({ key, exists: key !== 'new-imported', size: 12 })), overwrite: 1, skipped: input.skipExpired ? ['expired'] : [], bytes: 22 }
        }
      } else if (url.path.endsWith('/kv/apply') || url.path.endsWith('/kv/resolve')) {
        const input = body(), resolve = url.path.endsWith('/resolve'); fixture.requests.push(input)
        if (!resolve) fixture.writes++
        const taskId = (++fixture.tasks).toString(16).padStart(24, '0')
        const task = { taskId, kind: `apps.resources.kv.${resolve ? 'resolve' : input.mode}`, target: 'account:legacy', state: 'succeeded', phase: 'completed', result: { entryId: entry.id, kvVerified: true, verifyRequired: false } }
        if (fixture.mode === 'unknown' && !resolve) {
          entry.kvIntent = { taskId, mode: input.mode, requestSha256: 'b'.repeat(64), targets: [{ key: 'unknown', exists: true, size: 1 }], createdAt: new Date().toISOString() }
          task.state = 'failed'; task.result = { entryId: entry.id, verifyRequired: true }
        } else { delete entry.kvIntent }
        entry.revision++
        if (resolve && input.acceptUnchecked) task.result = { entryId: entry.id, verifyRequired: false, acceptedUnchecked: true }
        // Simulate terminal SSE arriving before the HTTP task acknowledgement.
        await page.evaluate(task => { window.kvTasks.value = [task] }, task)
        result = { ...task, state: 'running', result: undefined }; status = 202
      } else if (request.method() !== 'GET') throw Error(`unexpected write ${url.path}`)
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/ResourceManagerDialog.vue')
        window.kvTasks = ref([])
        createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'pages', tasks: window.kvTasks.value }) }).mount('#app')
      })
      await button('管理资源 site-data').click(); await button('浏览 KV 内容').click()
    }
    const button = name => page.getByRole('button', { name, exact: true })
    async function confirm({ overwrite = true, label = '确认写入键值' } = {}) {
      await page.getByLabel('确认 KV 命名空间', { exact: true }).fill('site-data')
      if (overwrite) await page.getByLabel('允许覆盖已存在键的值、元数据和过期时间').check()
      await page.getByLabel('确认数据变更，旧值无法通过配置备份或应用版本回滚恢复').check()
      await button(label).click()
    }
    for (const width of [1280, 390]) {
      fixture.mode = 'normal'; await page.setViewportSize({ width, height: 900 }); await mount()
      await button(`查看键 ${key}`).click(); await page.getByText('truncated preview', { exact: true }).waitFor()
      await button('编辑完整键值').click()
      if (await page.getByLabel('完整 KV 键值', { exact: true }).inputValue() !== 'complete fixture value' || await page.getByLabel('KV 元数据 JSON', { exact: true }).inputValue() !== '{"large":9007199254740993}') throw Error('editor used truncated value or lost metadata precision')
      await page.getByLabel('完整 KV 键值', { exact: true }).fill('edited full value')
      fixture.failPreview = true; await button('预览数据变更').click()
      await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(n => n.textContent.includes('预览数据变更')).disabled)
      if (await page.getByLabel('完整 KV 键值', { exact: true }).inputValue() !== 'edited full value') throw Error('failure cleared draft')
      await button('预览数据变更').click(); await button('确认写入键值').waitFor()
      if (await button('确认写入键值').isEnabled()) throw Error('write enabled before confirmations')
      await button('确认写入键值').scrollIntoViewIfNeeded()
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v045-kv-edit-${width}.png`, fullPage: true })
      await confirm(); await button(`查看键 ${key}`).waitFor()
      if (fixture.requests.at(-1).values[0].metadataJSON !== '{"large":9007199254740993}') throw Error('metadata changed during submission')
      await button(`查看键 ${key}`).click(); await button('删除键').click(); await button('预览数据变更').click()
      await confirm({ overwrite: false, label: '确认删除键' }); await button(`查看键 ${key}`).waitFor()
      await button('导入 ZIP').click()
      await page.locator('input[type=file]').evaluate(input => { const transfer = new DataTransfer(); transfer.items.add(new File(['fixture ZIP validated by backend tests'], 'export.zip', { type: 'application/zip' })); input.files = transfer.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
      await page.getByLabel('跳过已过期或将在 60 秒内过期的键；保留其余键的绝对过期时间').check()
      await button('预览数据变更').click(); await button('确认导入数据').waitFor()
      await button('确认导入数据').scrollIntoViewIfNeeded()
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v045-kv-import-${width}.png`, fullPage: true })
      await confirm({ label: '确认导入数据' }); await button(`查看键 ${key}`).waitFor()
      fixture.mode = 'unknown'; await button('新建键').click()
      await page.getByLabel('KV 键名', { exact: true }).fill('unknown'); await page.getByLabel('完整 KV 键值', { exact: true }).fill('uncertain')
      await button('预览数据变更').click(); await confirm(); await page.getByRole('heading', { name: 'KV 数据变更待核验', exact: true }).waitFor()
      await button('返回资源管理').click(); await button('浏览 KV 内容').click()
      await page.getByRole('heading', { name: 'KV 数据变更待核验', exact: true }).waitFor()
      const before = fixture.writes
      await page.getByLabel('确认 KV 命名空间', { exact: true }).fill('site-data')
      await button('只读核验数据变更').click(); await button(`查看键 ${key}`).waitFor()
      if (fixture.writes !== before) throw Error('verification replayed write')
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(n => n.scrollWidth <= n.clientWidth))
      if (!fits) throw Error('mutation dialog overflow')
      results.push({ width, fullValue: true, metadataPrecision: true, failurePreservesDraft: true, confirmations: true, earlyTerminalSSE: true, import: true, pendingReopens: true, readOnlyRecovery: true, fits })
    }
    if (errors.length) throw Error(JSON.stringify(errors))
    return { results, errors, writes: fixture.writes }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}`) }
  finally { await context.close() }
}
