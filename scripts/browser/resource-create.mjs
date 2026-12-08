export default async function resourceCreate(browserPage, { baseURL = 'http://127.0.0.1:19229', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage()
  try {
    const pageErrors = [], results = []
    page.setDefaultTimeout(8000)
    page.on('pageerror', error => pageErrors.push(error.message))
    const fixture = { seq: 0, writes: 0, deploys: 0, intents: [], resources: [], mode: 'success', requests: [] }
    const now = new Date().toISOString()
    await page.route('**/api/**', async route => {
      const req = route.request(), url = await page.evaluate(raw => ({path: new URL(raw).pathname, query: Object.fromEntries(new URL(raw).searchParams)}), req.url()), path = url.path
      let result = {}
      if (path.endsWith('/resources/intents')) result = { items: fixture.intents }
      else if (path.endsWith('/resources') && req.method() === 'GET') result = { items: fixture.resources.filter(item => item.type === url.query.type && (item.jurisdiction || '') === (url.query.jurisdiction || '')) }
      else if (path.endsWith('/resources') && req.method() === 'POST') {
        const body = req.postDataJSON(), id = (++fixture.seq).toString(16).padStart(24, '0')
        fixture.requests.push(body); fixture.writes++
        const resource = { type: body.type, name: body.name, id: body.type === 'r2_bucket' ? body.name : body.type === 'd1' ? '11111111-2222-3333-4444-555555555555' : 'a'.repeat(32), jurisdiction: body.jurisdiction }
        fixture.resources.push(resource)
        if (fixture.mode === 'lost') fixture.intents.push({ taskId: id, type: body.type, name: body.name, provider: body.provider, jurisdiction: body.jurisdiction, createdAt: now })
        result = { taskId: id, kind: 'apps.resources.create', state: fixture.mode === 'lost' ? 'failed' : 'succeeded', result: fixture.mode === 'lost' ? { verifyRequired: true, intentId: id } : { resourceVerified: true, resource } }
        if (fixture.mode === 'early') {
          await page.evaluate(task => window.fixtureResourceState.tasks = [task, ...window.fixtureResourceState.tasks], result)
          result = {...result, state: 'queued', result: undefined}
        }
      } else if (path.endsWith('/resources/resolve')) {
        const body = req.postDataJSON(), intent = fixture.intents.find(item => item.taskId === body.intentId)
        if (!intent || body.confirmName !== intent.name) throw Error('wrong resolution confirmation')
        const resource = fixture.resources.find(item => item.name === intent.name)
        const value = body.abandon ? { abandoned: true } : body.resourceId ? { accepted: true, resourceVerified: true, resource } : { verifyRequired: true, intentId: intent.taskId, candidates: [resource] }
        if (body.abandon || body.resourceId) fixture.intents = fixture.intents.filter(item => item !== intent)
        result = { taskId: (++fixture.seq).toString(16).padStart(24, '0'), kind: 'apps.resources.resolve', state: 'succeeded', result: value }
      } else if (req.method() !== 'GET') fixture.deploys++
      await route.fulfill({ status: req.method() === 'POST' ? 202 : 200, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount(provider = 'workers') {
      await page.evaluate(async provider => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Parent } = await import('/src/components/WorkerCreateDialog.vue')
        const { default: Bindings } = await import('/src/components/WorkerResourceBindings.vue')
        const state = reactive({ tasks: [], rows: [], busy: false })
        window.fixtureResourceState = state
        createApp({ render() {
          const onChanged = task => {
            if (!task) return
            const known = state.tasks.find(item => item.taskId === task.taskId)
            state.tasks = [known && !['queued', 'running'].includes(known.state) ? known : task, ...state.tasks.filter(item => item.taskId !== task.taskId)]
          }
          return provider === 'workers' ? h(Parent, { accountId: 'legacy', tasks: state.tasks, onChanged }) : h(Bindings, { accountId: 'legacy', provider, tasks: state.tasks, modelValue: state.rows, disabled: state.busy, 'onUpdate:modelValue': rows => state.rows = rows, onBusy: busy => state.busy = busy, onChanged })
        } }).mount('#app')
      }, provider)
    }
    const modal = () => page.getByRole('dialog', { name: '新建云端资源', exact: true })
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await mount()
      for (const [index, type] of ['kv_namespace', 'd1', 'r2_bucket'].entries()) {
        fixture.mode = index === 1 ? 'early' : 'success'
        await page.getByRole('button', { name: '添加资源绑定', exact: true }).click()
        const row = page.locator('.resource-binding-row').nth(index)
        await row.getByLabel('绑定名称', { exact: true }).fill(`DATA_${index}`)
        await row.getByLabel('资源类型', { exact: true }).selectOption(type)
        if (type === 'r2_bucket') await row.getByLabel('R2 管辖区域', { exact: true }).selectOption('eu')
        await row.getByRole('button', { name: '新建此类资源', exact: true }).click()
        await modal().getByLabel('资源名称', { exact: true }).fill(`resource-${width}-${index}`)
        await modal().getByLabel('再次输入完整名称', { exact: true }).fill('wrong')
        if (await modal().getByRole('button', { name: '新建资源', exact: true }).isEnabled()) throw Error('missing resource name confirmation')
        await modal().getByLabel('再次输入完整名称', { exact: true }).fill(`resource-${width}-${index}`)
        if (screenshotDir && index === 2) await page.screenshot({ path: `${screenshotDir}/v038-resource-create-${width}.png`, fullPage: true })
        await modal().getByRole('button', { name: '新建资源', exact: true }).click()
        await modal().waitFor({ state: 'detached' })
        await page.waitForFunction(({ index, type }) => document.querySelectorAll('.resource-binding-row')[index]?.querySelector('select[aria-label="选择资源"]')?.value === (type === 'r2_bucket' ? `resource-${innerWidth}-${index}` : type === 'd1' ? '11111111-2222-3333-4444-555555555555' : 'a'.repeat(32)), { index, type })
      }
      fixture.mode = 'lost'
      await page.getByRole('button', { name: '新建资源', exact: true }).click()
      await modal().getByLabel('资源名称', { exact: true }).fill(`lost-${width}`)
      await modal().getByLabel('再次输入完整名称', { exact: true }).fill(`lost-${width}`)
      await modal().getByRole('button', { name: '新建资源', exact: true }).click()
      await modal().getByLabel('输入完整资源名称确认', { exact: true }).fill(`lost-${width}`)
      const before = fixture.writes
      await modal().getByRole('button', { name: '只读核验', exact: true }).click()
      await modal().getByLabel('选择接受的资源', { exact: true }).selectOption('a'.repeat(32))
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v038-resource-recovery-${width}.png`, fullPage: true })
      await modal().getByRole('button', { name: '接受所选资源', exact: true }).click()
      await modal().waitFor({ state: 'detached' })
      if (fixture.writes !== before || fixture.intents.length || fixture.deploys) throw Error('recovery repeated create or deployed application')
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)
      if (!fits) throw Error('viewport overflow')
      results.push({ width, types: 3, noReplay: true, fits })
      fixture.mode = 'success'
    }
    await mount('pages')
    await page.getByRole('button', { name: '新建资源', exact: true }).click()
    await modal().getByLabel('资源名称', { exact: true }).fill('pages-resource')
    await modal().getByLabel('再次输入完整名称', { exact: true }).fill('pages-resource')
    await modal().getByRole('button', { name: '新建资源', exact: true }).click()
    await modal().waitFor({ state: 'detached' })
    if (fixture.requests.at(-1).provider !== 'pages' || fixture.deploys || pageErrors.length) throw Error(JSON.stringify({ requests: fixture.requests, deploys: fixture.deploys, pageErrors }))
    return { results, providerIsolation: true, writes: fixture.writes, deploys: fixture.deploys, pageErrors }
  } catch (cause) {
    throw Error(`${cause.message}\n${await page.locator('body').innerText()}\n${JSON.stringify(await page.locator('dialog').evaluateAll(nodes => nodes.map(node => ({title: node.querySelector('h2')?.textContent, fields: [...node.querySelectorAll('fieldset')].map(field => field.disabled), selects: [...node.querySelectorAll('select')].map(select => ({label: select.labels?.[0]?.textContent, disabled: select.matches(':disabled')}))}))))}`)
  } finally { await context.close() }
}
