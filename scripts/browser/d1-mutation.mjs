export default async function d1Mutation(browserPage, { baseURL = 'http://127.0.0.1:19379', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage(), results = [], errors = []
  let entry, mode = 'complete', submissions = 0, resolves = 0
  const id = 'e'.repeat(24), hash = 'a'.repeat(64), sql = "INSERT INTO users VALUES(9007199254740993, 'private-value');"
  const button = name => page.getByRole('button', { name, exact: true })
  const tasks = async items => page.evaluate(items => { window.d1SQLTasks.value = items }, items)
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('?')[0]
      let value = {}, status = 200
      if (path.endsWith('/managed')) value = { items: [entry] }
      else if (path.endsWith('/tables')) value = { items: [], offset: 0, hasMore: false }
      else if (path.endsWith('/preview')) {
        const body = request.postDataJSON()
        if (body.sql !== sql || body.revision !== entry.revision) throw Error('wrong preview draft')
        value = { fingerprint: hash, sha256: hash, bytes: sql.length, repeated: true }
      } else if (path.endsWith('/apply') || path.endsWith('/resolve')) {
        const resolving = path.endsWith('/resolve')
        const multipart = request.headers()['content-type'].startsWith('multipart/')
        const body = multipart ? null : request.postDataJSON()
        if (!request.headers()['idempotency-key']) throw Error('missing idempotency')
        if (body && (body.confirmName !== entry.resource.name || body.revision !== entry.revision)) throw Error('wrong confirmation')
        if (!resolving && body && (!body.confirmImpact || !body.confirmRepeat || body.fingerprint !== hash)) throw Error('missing execution confirmation')
        if (resolving) resolves++; else submissions++
        if (mode === 'fail') { status = 503; value = { error: { message: 'fixture submission failure' } }; mode = 'complete' }
        else {
          const record = { taskId: `operation-${submissions}`, purpose: 'migrate', label: 'v1', sha256: hash, bytes: sql.length, createdAt: new Date().toISOString() }
          const outcome = resolving && body.acceptUnchecked ? 'unchecked' : 'complete'
          entry.revision++
          if (mode === 'unknown') entry.d1Intent = { ...record, stage: 'polling', bookmark: 'mark' }
          else { delete entry.d1Intent; entry.d1History = [{ ...record, outcome, finishedAt: new Date().toISOString(), queries: 1, rowsWritten: 1 }] }
          const task = { taskId: `task-${submissions}-${resolves}`, kind: `apps.resources.d1.${resolving ? 'resolve' : 'execute'}`, targetId: 'account:legacy', startedAt: new Date().toISOString(), state: mode === 'unknown' ? 'failed' : 'succeeded', phase: 'executing_d1_sql', result: { entryId: id, verifyRequired: mode === 'unknown', ...(mode === 'unknown' ? {} : { d1Outcome: outcome }) } }
          await tasks([task])
          value = { ...task, state: 'queued', result: undefined }
        }
      } else if (path.includes('/d1/')) throw Error('unexpected D1 route ' + path)
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
    })
    await page.goto(baseURL)
    async function mount() {
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Dialog } = await import('/src/components/ResourceManagerDialog.vue')
        window.d1SQLTasks = ref([])
        createApp({ render: () => h(Dialog, { accountId: 'legacy', provider: 'pages', tasks: window.d1SQLTasks.value }) }).mount('#app')
      })
      await button('管理资源 site-db').click(); await button('浏览 D1 内容').click()
      await button('SQL 脚本与记录').click()
    }
    async function prepare() {
      await page.getByLabel('SQL 用途', { exact: true }).selectOption('migrate')
      await page.getByLabel('SQL 版本标签', { exact: true }).fill('v1')
      await page.getByLabel('SQL 脚本', { exact: true }).fill(sql)
      await button('预览 SQL 操作').click()
      await page.getByText('SHA256 ' + hash, { exact: true }).waitFor()
      await page.getByLabel('确认 SQL 数据库', { exact: true }).fill('site-db')
      await page.getByRole('checkbox', { name: '确认执行此脚本并接受数据变更及短暂查询影响', exact: true }).check()
      if (await button('执行 SQL 脚本').isEnabled()) throw Error('duplicate execution lacked confirmation')
      await page.getByRole('checkbox', { name: '最近记录中存在相同摘要或迁移标签，确认再次执行', exact: true }).check()
    }
    async function idle() { await page.waitForFunction(() => ![...document.querySelectorAll('button')].find(n => n.textContent.includes('返回资源管理'))?.disabled) }
    async function fits() { return page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(n => n.scrollWidth <= n.clientWidth && n.getBoundingClientRect().left >= 0 && n.getBoundingClientRect().right <= innerWidth)) }
    for (const width of [1280, 390]) {
      entry = { id, provider: 'pages', ownership: 'referenced', revision: 1, createdAt: new Date().toISOString(), resource: { type: 'd1', id: '11111111-2222-4333-8444-555555555555', name: 'site-db' } }
      await page.setViewportSize({ width, height: 900 }); await mount(); await prepare()
      await page.getByLabel('SQL 版本标签', { exact: true }).fill('changed')
      if (await button('执行 SQL 脚本').count()) throw Error('changed draft kept preview')
      await prepare()
      if (!(await fits())) throw Error('SQL form overflows viewport')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v047-d1-sql-${width}.png`, fullPage: true })
      mode = 'fail'; await button('执行 SQL 脚本').click(); await idle()
      if (await page.getByLabel('SQL 脚本', { exact: true }).inputValue() !== sql || !(await button('执行 SQL 脚本').isEnabled())) throw Error('failure lost SQL/confirmation')
      await button('执行 SQL 脚本').click()
      await page.getByText('执行成功', { exact: false }).waitFor()
      if (await page.getByLabel('SQL 脚本', { exact: true }).inputValue() !== '') throw Error('successful SQL retained draft')
      await prepare(); mode = 'unknown'; await button('执行 SQL 脚本').click()
      await button('继续查询执行结果').waitFor()
      const before = submissions
      await button('返回资源管理').click(); await button('浏览 D1 内容').click()
      await button('继续查询执行结果').waitFor()
      await page.getByLabel('确认 SQL 数据库', { exact: true }).fill('site-db')
      mode = 'complete'; await button('继续查询执行结果').click(); await page.getByLabel('SQL 用途', { exact: true }).waitFor()
      if (submissions !== before) throw Error('resume repeated SQL')
      await button('返回资源管理').click(); await button('浏览 D1 内容').click(); await button('SQL 脚本与记录').click()
      await page.getByLabel('SQL 脚本', { exact: true }).fill(sql)
      await page.evaluate(() => { window.d1SQLTasks.value = JSON.parse(JSON.stringify(window.d1SQLTasks.value)) })
      if (await page.getByLabel('SQL 脚本', { exact: true }).inputValue() !== sql) throw Error('historical task refresh erased new SQL draft')
      await prepare(); mode = 'unknown'; await button('执行 SQL 脚本').click(); await button('继续查询执行结果').waitFor()
      await page.getByLabel('确认 SQL 数据库', { exact: true }).fill('site-db')
      await page.getByRole('checkbox', { name: '明确接受未核验结果，仅解除本地操作锁，不代表执行成功', exact: true }).check()
      mode = 'complete'; await button('接受未核验结果').click(); await page.getByText('已接受未核验结果', { exact: false }).waitFor()
      if (!(await fits())) throw Error('SQL history overflows viewport')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v047-d1-history-${width}.png`, fullPage: true })
      await button('SQL 文件').click()
      await page.locator('input[type=file]').evaluate((input, sql) => { const transfer = new DataTransfer(); transfer.items.add(new File([sql], 'migration.sql', { type: 'application/sql' })); input.files = transfer.files; input.dispatchEvent(new Event('change', { bubbles: true })) }, sql)
      await page.getByText(`migration.sql · ${sql.length} 字节`, { exact: true }).waitFor()
      results.push({ width, confirmation: true, failedDraftPreserved: true, earlyTerminal: true, reloadHistory: true, resumeWithoutExecution: true, uncheckedDistinct: true, uploadSelected: true, fits: true })
    }
    if (errors.length) throw Error(errors.join('\n'))
    return { results, submissions, resolves }
  } catch (error) {
    throw new Error(`${error.message}\n${await page.locator('body').innerText()}\n${errors.join('\n')}`)
  } finally { await context.close() }
}
