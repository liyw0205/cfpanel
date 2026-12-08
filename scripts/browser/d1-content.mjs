export default async function d1Content(browserPage, { baseURL = 'http://127.0.0.1:19379', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext({ acceptDownloads: true })
  const page = await context.newPage(), results = [], errors = []
  const entry = { id: 'e'.repeat(24), provider: 'pages', ownership: 'referenced', revision: 1, createdAt: new Date().toISOString(), resource: { type: 'd1', id: '11111111-2222-4333-8444-555555555555', name: 'site-db' } }
  const longName = '中文"; DROP TABLE users;--' + '长表名'.repeat(18)
  const fixture = { failRead: false, failExport: false, failDownload: false, exports: [], downloads: 0, reads: 0, task: null, hold: false, release: null }
  const table = { name: longName, type: 'table', sql: 'CREATE TABLE "quoted" (id INTEGER, value TEXT, nullable TEXT, binary BLOB)' }
  const setTasks = async items => page.evaluate(items => { window.d1FixtureTasks.value = items }, items)
  const button = name => page.getByRole('button', { name, exact: true })
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  try {
    await page.route('**/api/**', async route => {
      const request = route.request()
      const url = await page.evaluate(raw => { const value = new URL(raw); return { path: value.pathname, query: Object.fromEntries(value.searchParams) } }, request.url())
      let result = {}, status = 200
      if (url.path.endsWith('/managed')) result = { items: [entry] }
      else if (url.path.includes('/d1/')) {
        if (request.method() === 'POST') {
          if (!url.path.endsWith('/export')) throw Error('unexpected D1 mutation')
          const body = request.postDataJSON()
          if (body.revision !== 1 || body.confirmName !== 'site-db' || !body.confirmImpact || !request.headers()['idempotency-key']) throw Error('missing confirmation/idempotency')
          fixture.exports.push(body)
          if (fixture.failExport) { fixture.failExport = false; status = 403; result = { error: { code: 'cloudflare_api', message: 'D1 导出请求失败' } } }
          else {
            const task = { taskId: 'task-' + fixture.exports.length, kind: 'apps.resources.d1.export', targetId: 'account:legacy', state: 'succeeded', phase: 'exporting_d1', startedAt: new Date().toISOString(), result: { entryId: entry.id, d1Export: { entryId: entry.id, revision: 1, options: body.options, startedAt: new Date().toISOString(), status: 'complete', bookmark: 'opaque-bookmark' } } }
            fixture.task = task
            await setTasks([task])
            // Deliver a terminal event before the older queued command response.
            result = { ...task, state: 'queued', result: undefined }
          }
        } else {
          if (url.query.revision !== '1') throw Error('missing revision')
          fixture.reads++
          if (fixture.hold) { fixture.hold = false; await new Promise(resolve => { fixture.release = resolve }) }
          if (fixture.failRead) { fixture.failRead = false; status = 403; result = { error: { code: 'cloudflare_api', message: 'D1 读取权限不足' } } }
          else if (url.path.endsWith('/tables')) result = { items: url.query.offset === '50' ? [{ name: 'empty', type: 'table', sql: 'CREATE TABLE empty(id)' }] : [table], offset: Number(url.query.offset || 0), hasMore: url.query.offset !== '50' }
          else if (url.path.endsWith('/rows')) result = { table: url.query.table === 'empty' ? { name: 'empty', type: 'table', sql: 'CREATE TABLE empty(id)' } : table, columns: ['id', 'value', 'nullable', 'binary'], rows: url.query.table === 'empty' || url.query.offset === '50' ? [] : [['9007199254740993', JSON.stringify('<script>window.d1Executed=true</script>'), 'null', '[0,255]']], offset: Number(url.query.offset || 0), hasMore: url.query.table !== 'empty' && url.query.offset !== '50' }
          else if (url.path.endsWith('/download')) {
            fixture.downloads++
            if (fixture.failDownload) { fixture.failDownload = false; status = 502; result = { error: { code: 'd1_export_failed', message: 'D1 下载暂时失败' } } }
            else { await route.fulfill({ status: 200, contentType: 'application/sql', body: 'CREATE TABLE fixture(id INTEGER);' }); return }
          } else throw Error('unhandled D1 path')
        }
      }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/ResourceManagerDialog.vue')
        window.d1FixtureTasks = ref([])
        createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'pages', tasks: window.d1FixtureTasks.value }) }).mount('#app')
      })
      await button('管理资源 site-db').click(); await button('浏览 D1 内容').click(); await button(`查看 D1 表 ${longName}`).waitFor()
    }
    async function idle() { await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(n => n.textContent.includes('返回资源管理'))?.disabled) }
    async function fits() { return page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(n => n.scrollWidth <= n.clientWidth && n.getBoundingClientRect().left >= 0 && n.getBoundingClientRect().right <= innerWidth)) }
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); await mount()
      fixture.failRead = true; await button('刷新 D1 表列表').click(); await idle()
      if (!(await button(`查看 D1 表 ${longName}`).count())) throw Error('failed refresh discarded table list')
      await button(`查看 D1 表 ${longName}`).click()
      await page.getByText('9007199254740993', { exact: true }).waitFor()
      await page.getByText('<script>window.d1Executed=true</script>', { exact: true }).waitFor()
      if (await page.evaluate(() => !!window.d1Executed)) throw Error('cell executed as HTML')
      await page.getByText('建表定义', { exact: true }).click()
      if (!(await fits())) throw Error('D1 rows overflow viewport')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v046-d1-rows-${width}.png`, fullPage: true })
      await button('下一页 D1 记录').click(); await page.getByText('当前页没有记录', { exact: true }).waitFor()
      await button('上一页 D1 记录').click(); await page.getByText('9007199254740993', { exact: true }).waitFor()
      fixture.hold = true; await button('刷新 D1 表数据').click(); await button('取消读取').waitFor(); await button('取消读取').click()
      fixture.release?.(); fixture.release = null; await idle()
      if (!(await page.getByText('9007199254740993', { exact: true }).count())) throw Error('cancel discarded rows')
      await button('返回表列表').click(); await button('下一页 D1 表').click(); await button('查看 D1 表 empty').click()
      await page.getByText('当前页没有记录', { exact: true }).waitFor()
      await button('返回表列表').click(); await button('上一页 D1 表').click(); await button(`查看 D1 表 ${longName}`).click()
      await button('导出此表').click()
      if (await button('创建 SQL 导出').isEnabled()) throw Error('export allowed without consent')
      await page.getByLabel('D1 导出内容', { exact: true }).selectOption('schema')
      await page.getByLabel('输入数据库名称确认', { exact: true }).fill('site-db')
      await page.getByRole('checkbox').check()
      fixture.failExport = true; await button('创建 SQL 导出').click(); await idle()
      if (await page.getByLabel('输入数据库名称确认', { exact: true }).inputValue() !== 'site-db' || !(await page.getByRole('checkbox').isChecked())) throw Error('failed export lost draft')
      await button('创建 SQL 导出').click(); await button('下载 SQL').waitFor(); await idle()
      if (fixture.exports.at(-1).options.table !== longName || fixture.exports.at(-1).options.mode !== 'schema') throw Error('export scope changed')
      const exportsBefore = fixture.exports.length
      fixture.failDownload = true; await button('下载 SQL').click(); await idle()
      const downloaded = page.waitForEvent('download'); await button('下载 SQL').click()
      if ((await downloaded).suggestedFilename() !== `d1-${entry.resource.id}.sql` || fixture.exports.length !== exportsBefore) throw Error('download reinitialized export')
      await idle()
      if (!(await fits())) throw Error('D1 export form overflows')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v046-d1-export-${width}.png`, fullPage: true })
      await button('返回资源管理').click(); await button('浏览 D1 内容').click(); await button('导出 SQL').click(); await button('下载 SQL').waitFor()
      const pending = { ...fixture.task, state: 'interrupted', result: { ...fixture.task.result, d1Export: { ...fixture.task.result.d1Export, status: 'active' } } }
      await setTasks([pending]); await button('继续查询导出').click(); await button('下载 SQL').waitFor()
      if (fixture.exports.at(-1).resumeTaskId !== pending.taskId) throw Error('resume omitted original task')
      await idle()
      const running = { ...fixture.task, state: 'running', result: { ...fixture.task.result, d1Export: { ...fixture.task.result.d1Export, status: 'active' } } }
      await setTasks([running]); await page.getByRole('progressbar', { name: 'D1 导出进度' }).waitFor()
      if (!(await button('返回资源管理').isEnabled())) throw Error('export prevented leaving dialog')
      await button('返回资源管理').click(); await button('浏览 D1 内容').click(); await page.getByRole('progressbar', { name: 'D1 导出进度' }).waitFor()
      await setTasks([{ ...fixture.task, result: { ...fixture.task.result, d1Export: { ...fixture.task.result.d1Export, startedAt: new Date(Date.now() - 7200000).toISOString() } } }])
      await page.getByText('下载期已过', { exact: true }).waitFor()
      if (await button('下载 SQL').count()) throw Error('expired task offered download')
      results.push({ width, fits: true, precision: true, cancellation: true, failedDraft: true, earlyTerminal: true, resume: true, reopen: true, expiry: true })
    }
    if (errors.length) throw Error(JSON.stringify(errors))
    return { results, reads: fixture.reads, downloads: fixture.downloads, errors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}`) }
  finally { fixture.release?.(); await context.close() }
}
