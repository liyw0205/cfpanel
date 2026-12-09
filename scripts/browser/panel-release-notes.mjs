export default async function panelReleaseNotes(browserPage, { baseURL = 'http://127.0.0.1:19639', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], results = [], now = new Date().toISOString()
  let held, reads = 0
  const items = Array.from({ length: 69 }, (_, i) => ({ tag_name: `v0.${58 - i}.0`, body: `发布说明 ${i}\n- 改进更新体验`, published_at: now }))
  page.on('pageerror', error => errors.push(error.message))
  page.setDefaultTimeout(10000)
  await page.clock.install()
  await page.route('**/api/**', async route => {
    const path = route.request().url().split('/api/')[1].split('?')[0]
    if (route.request().method() !== 'GET') throw Error(`unexpected write: ${path}`)
    const send = data => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(data) })
    if (path === 'panel-update/releases') { reads++; held = route; return }
    if (path === 'panel-update/state') return send({ phase: 'idle' })
    if (path === 'panel-update/sources') return send({ items: [{ id: 'direct', name: 'GitHub 直连' }] })
    if (path === 'status') return send({ version: 'v0.53.0' })
    if (path === 'auth/state') return send({ setupRequired: true })
    throw Error(`unexpected API: ${path}`)
  })
  try {
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await page.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Panel } = await import('/src/components/PanelUpdateView.vue')
        const info = ref({ current: 'v0.53.0', latest: 'v0.58.0', target: 'linux-amd64', available: true, installable: true, stale: false, checkedAt: new Date().toISOString() })
        const checks = { info, error: ref(''), checking: ref(), selection: ref(''), verified: ref(true), select(value) { this.selection.value = value }, invalidate() {}, isVerified() { return true }, async refresh() {} }
        createApp({ render: () => h(Panel, { currentVersion: 'v0.53.0', platform: 'linux/amd64', channel: 'stable', checks }) }).mount('#app')
      })
      await page.getByText('正在加载更新说明…', { exact: true }).waitFor()
      await page.clock.runFor(12000)
      if (!held || !await page.getByText('正在加载更新说明…', { exact: true }).isVisible() || await page.getByText('更新说明暂时无法加载', { exact: true }).count()) throw Error('notes aborted at old 10s deadline')
      const pending = held; held = undefined
      await pending.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ items }) })
      await page.getByRole('heading', { name: 'v0.58.0 更新说明', exact: true }).waitFor()
      await page.locator('.choice-trigger').first().click()
      const dialog = page.getByRole('dialog')
      await dialog.waitFor()
      if (await dialog.getByRole('button', { name: 'v0.57.0', exact: false }).count() !== 1) throw Error('versions missing')
      await dialog.getByRole('button', { name: 'v0.57.0', exact: false }).click()
      await page.getByRole('heading', { name: 'v0.57.0 更新说明', exact: true }).waitFor()
      const fits = await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)
      if (!fits) throw Error('update page overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/panel-release-notes-${width}.png`, fullPage: true })
      results.push({ width, delayedNotesLoaded: true, versions: items.length, selectionNotesLoaded: true, fits })
    }
    if (errors.length || reads !== 2) throw Error(JSON.stringify({ errors, reads }))
    return { results, reads, errors }
  } finally { await context.close() }
}
