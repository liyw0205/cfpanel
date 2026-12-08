export default async function resourceLifecycle(browserPage, { baseURL = 'http://127.0.0.1:19319', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage()
  const fixture = { seq: 0, items: [], mode: 'normal', deletes: 0, verifies: 0, writes: [], failRegister: false, registerKeys: [] }
  const pageErrors = [], results = [], now = new Date().toISOString()
  const record = (name, type = 'kv_namespace', ownership = 'created') => ({ id: (++fixture.seq).toString(16).padStart(24, '0'), provider: 'workers', ownership, revision: 1, createdAt: now, resource: { name, type, id: type === 'r2_bucket' ? name : type === 'd1' ? '11111111-2222-3333-4444-555555555555' : fixture.seq.toString(16).padStart(32, '0'), createdAt: now } })
  const candidates = [{ id: 'b'.repeat(32), type: 'kv_namespace', name: 'existing-data' }]
  page.setDefaultTimeout(8000)
  page.on('pageerror', error => pageErrors.push(error.message))
  try {
    await page.route('**/api/**', async route => {
      const req = route.request(), path = await page.evaluate(raw => new URL(raw).pathname, req.url())
      let result = {}, status = req.method() === 'POST' ? 202 : 200
      if (path.endsWith('/resources/managed')) result = { items: fixture.items }
      else if (path.endsWith('/resources/intents')) result = { items: [] }
      else if (path.endsWith('/resources') && req.method() === 'GET') result = { items: candidates }
      else if (path.endsWith('/resources/register')) {
        const body = req.postDataJSON()
        fixture.registerKeys.push(req.headers()['idempotency-key'])
        if (fixture.failRegister) { fixture.failRegister = false; status = 503; result = { code: 'unavailable', message: 'fixture temporarily unavailable' } }
        else {
          if (body.confirmName !== candidates[0].name || body.resourceId !== candidates[0].id) throw Error('invalid register confirmation')
          const entry = { ...record(body.confirmName, body.type, 'referenced'), provider: body.provider, resource: candidates[0] }
          fixture.items.push(entry)
          result = { taskId: (++fixture.seq).toString(16).padStart(24, '0'), kind: 'apps.resources.register', state: 'succeeded', result: { registered: true, record: entry } }
        }
      } else if (/\/resources\/managed\/[a-f0-9]+\//.test(path)) {
        const [, entryId, action] = path.match(/\/managed\/([a-f0-9]+)\/(\w+)$/), body = req.postDataJSON()
        const entry = fixture.items.find(item => item.id === entryId)
        if (!entry || body.revision !== entry.revision) throw Error('stale resource revision')
        let value = { entryId }, state = 'succeeded'
        fixture.writes.push({ action, body })
        if (action === 'preview') {
          const references = fixture.mode === 'shared' ? [{ provider: 'workers', application: 'shared-consumer', environment: 'version', versionId: 'version-1', binding: 'DATA' }] : []
          const blockers = references.length ? ['资源仍被历史版本引用，请先解除引用'] : entry.ownership !== 'created' ? ['已有引用不授予删除权'] : []
          value.preview = { record: entry, remote: entry.resource, scanComplete: true, references, blockers, fingerprint: 'f'.repeat(64), checkedAt: now }
        } else {
          if (body.confirmName !== entry.resource.name) throw Error('missing full resource name')
          if (action === 'delete') {
            if (!body.confirmDataLoss || !body.confirmScope || body.fingerprint !== 'f'.repeat(64) || entry.deleteIntent || entry.ownership !== 'created') throw Error('unsafe DELETE')
            fixture.deletes++
            if (fixture.mode === 'lost') {
              entry.revision++; entry.deleteIntent = { taskId: 'e'.repeat(24), fingerprint: body.fingerprint, createdAt: now }
              value = { ...value, verifyRequired: true }; state = 'failed'
            } else { fixture.items = fixture.items.filter(item => item !== entry); value.resourceDeleted = true }
          } else if (action === 'verify') {
            if (!entry.deleteIntent) throw Error('verify without pending delete')
            fixture.verifies++
            if (fixture.mode === 'absent') { fixture.items = fixture.items.filter(item => item !== entry); value.resourceDeleted = true }
            else {
              value = { ...value, outcome: 'present', verifyRequired: true }
              if (body.acceptPresent) { delete entry.deleteIntent; entry.revision++; value.acceptedPresent = true; value.verifyRequired = false }
            }
          } else if (action === 'forget') {
            if (entry.deleteIntent) throw Error('forgot unresolved deletion')
            fixture.items = fixture.items.filter(item => item !== entry); value.forgotten = true
          }
        }
        result = { taskId: (++fixture.seq).toString(16).padStart(24, '0'), kind: `apps.resources.${action}`, state, result: value }
        if (fixture.mode === 'early' && action === 'preview') {
          await page.evaluate(task => window.fixtureLifecycleState.tasks = [task, ...window.fixtureLifecycleState.tasks], result)
          result = { ...result, state: 'queued', result: undefined }
        }
      } else if (path === '/api/apps/accounts') {
        result = { items: [{ id: 'legacy', name: 'fixture', accountId: 'c'.repeat(32), configured: true, revision: 1 }], global: {} }
      } else if (path.endsWith('/applications')) result = { items: [], records: [], checkedAt: now, stale: false, cacheMiss: false }
      else if (path.endsWith('/token')) result = {}
      else if (req.method() !== 'GET') throw Error(`unexpected mutation ${path}`)
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount(component = 'ResourceManagerDialog', provider = 'workers') {
      await page.evaluate(async ({ component, provider }) => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Component } = await import(`/src/components/${component}.vue`)
        const state = reactive({ tasks: [], open: true, busy: false, changed: 0 })
        window.fixtureLifecycleState = state
        const onChanged = task => {
          if (!task) return
          state.changed++
          const known = state.tasks.find(item => item.taskId === task.taskId)
          state.tasks = [known && !['queued', 'running'].includes(known.state) ? known : task, ...state.tasks.filter(item => item.taskId !== task.taskId)]
        }
        createApp({ render: () => state.open ? h(Component, { accountId: 'legacy', provider, modelValue: [], tasks: state.tasks, onChanged, onBusy: busy => state.busy = busy, onClose: () => state.open = false }) : null }).mount('#app')
      }, { component, provider })
    }
    const dialog = () => page.getByRole('dialog', { name: '云端资源管理', exact: true })
    const button = name => dialog().getByRole('button', { name, exact: true })
    async function select(name) { await button(`管理资源 ${name}`).click() }
    async function preview() {
      await button('预览引用与删除').click()
      await dialog().getByText('暂无已发现的引用', { exact: true }).waitFor()
    }
    async function confirm(name) {
      await dialog().getByLabel('输入完整资源名称确认', { exact: true }).fill(name)
      await dialog().getByLabel('确认永久删除此资源及其中数据；配置备份不包含资源内容', { exact: true }).check()
      if (await button('删除云端资源').isEnabled()) throw Error('missing scope confirmation allowed delete')
      await dialog().getByLabel('确认 Token 可访问本账号全部 Workers/Pages，且没有其他使用方或并行发布', { exact: true }).check()
    }
    for (const width of [1280, 390]) {
      fixture.items = [record(`owned-${width}`), record(`shared-${width}`), record(`bucket-${width}`, 'r2_bucket')]
      fixture.mode = 'normal'
      await page.setViewportSize({ width, height: 900 }); await mount()
      await select(`shared-${width}`); fixture.mode = 'shared'
      await button('预览引用与删除').click()
      await dialog().getByText('shared-consumer', { exact: false }).waitFor()
      if (await button('删除云端资源').isEnabled()) throw Error('shared resource delete enabled')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v043-resource-shared-${width}.png`, fullPage: true })
      await select(`bucket-${width}`); fixture.mode = 'normal'; await preview()
      await confirm(`bucket-${width}`)
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v043-resource-confirm-${width}.png`, fullPage: true })
      await button('删除云端资源').click()
      await button(`管理资源 bucket-${width}`).waitFor({ state: 'detached' })
      await select(`owned-${width}`); fixture.mode = 'early'; await preview()
      await confirm(`owned-${width}`); fixture.mode = 'lost'
      await button('删除云端资源').click()
      await button('只读核验删除').waitFor()
      if (await dialog().getByLabel('输入完整资源名称确认', { exact: true }).inputValue() !== `owned-${width}`) throw Error('delete failure lost name draft')
      const before = fixture.deletes
      await button('只读核验删除').click()
      await button('接受当前仍存在').waitFor()
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v043-resource-recovery-${width}.png`, fullPage: true })
      await button('接受当前仍存在').click(); await button('预览引用与删除').waitFor()
      if (fixture.deletes !== before || await button('删除云端资源').isEnabled()) throw Error('verify replayed DELETE or reused old preview')
      fixture.mode = 'normal'; await preview(); await confirm(`owned-${width}`); fixture.mode = 'lost'
      await button('删除云端资源').click(); await button('只读核验删除').waitFor(); fixture.mode = 'absent'
      await button('只读核验删除').click(); await button(`管理资源 owned-${width}`).waitFor({ state: 'detached' })
      await dialog().getByRole('tab', { name: '关联已有资源', exact: true }).click()
      await dialog().getByLabel('选择已有资源', { exact: true }).selectOption(candidates[0].id)
      await dialog().getByLabel('输入完整资源名称确认', { exact: true }).fill(candidates[0].name)
      fixture.failRegister = true
      await button('关联已有资源').click()
      await page.waitForFunction(() => window.fixtureLifecycleState.busy === false)
      if (await dialog().getByLabel('输入完整资源名称确认', { exact: true }).inputValue() !== candidates[0].name) throw Error('register failure lost draft')
      await button('关联已有资源').click()
      await button('预览引用与删除').waitFor()
      if (!fixture.registerKeys.at(-1) || fixture.registerKeys.at(-1) !== fixture.registerKeys.at(-2)) throw Error('failed request did not retain idempotency key')
      fixture.mode = 'normal'; await preview()
      if (await button('删除云端资源').isEnabled()) throw Error('existing resource acquired deletion rights')
      await dialog().getByLabel('输入完整资源名称确认', { exact: true }).fill(candidates[0].name)
      await dialog().getByLabel('只解除本机记录，保留云端资源及数据', { exact: true }).check()
      await button('解除本机记录').click(); await button(`管理资源 ${candidates[0].name}`).waitFor({ state: 'detached' })
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => { const rect = node.getBoundingClientRect(); return rect.left >= 0 && rect.right <= innerWidth }))
      if (!fits) throw Error('resource dialog overflow')
      await button('关闭').click(); await dialog().waitFor({ state: 'detached' })
      results.push({ width, sharedBlocked: true, confirmation: true, earlyCompletion: true, readonlyRecovery: true, registerRetry: true, fits })
    }
    await mount('WorkerResourceBindings', 'pages')
    await page.getByRole('button', { name: '云端资源管理', exact: true }).click(); await dialog().waitFor()
    await button('关闭').click(); await dialog().waitFor({ state: 'detached' })
    await mount('ApplicationsView')
    await page.getByRole('button', { name: '云端资源管理', exact: true }).click(); await dialog().waitFor()
    await button('关闭').click(); await dialog().waitFor({ state: 'detached' })
    if (pageErrors.length) throw Error(JSON.stringify(pageErrors))
    return { results, deletes: fixture.deletes, verifies: fixture.verifies, entries: true, pageErrors }
  } catch (cause) { throw Error(`${cause.message}\n${await page.locator('body').innerText()}`) }
  finally { await context.close() }
}
