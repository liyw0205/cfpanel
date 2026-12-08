export default async function sourceUpdates(browserPage, { baseURL = 'http://127.0.0.1:19449', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext(), page = await context.newPage()
  const errors = [], checks = [], origin = { type: 'github', repository: 'fixture/repo', ref: 'main', commit: 'a'.repeat(40) }
  let upstreamCalls = 0, imports = 0, cloudWrites = 0, provider = 'workers', mode = 'ahead', sequence = 0
  const stamp = () => new Date().toISOString()
  const params = target => ({ sourceId: 'd'.repeat(64), target, root: '.', config: 'wrangler.jsonc', environment: '', command: '', install: false, entry: 'index.ts', output: 'dist', compatibilityDate: '2026-01-01', compatibilityFlags: [] })
  const record = () => ({ name: 'site', profileId: 'legacy', accountId: '1'.repeat(32), provider, status: 'ready', ownership: 'created', revision: 1, fingerprint: 'fp', createdAt: stamp(), updatedAt: stamp(), pages: { projectId: 'project', productionBranch: 'main' }, buildSource: { receipt: { buildId: 'build', params: params(provider), image: 'image', wrangler: '4.171.1', artifactSha256: 'e'.repeat(64), createdAt: stamp(), review: [], origin }, taskId: 'attempt', environment: 'preview', recordedAt: stamp() } })
  const worker = { name: 'site', tag: 'tag', etag: 'etag', modifiedAt: stamp(), hasModules: true, hasAssets: false, compatibilityDate: '2026-01-01', compatibilityFlags: [], bindings: [], fingerprint: 'fp' }
  const project = { id: 'project', name: 'site', productionBranch: 'main', domains: [], source: 'direct_upload', fingerprint: 'fp', hasFunctions: false, functionsKnown: true, environments: { preview: { variables: [], compatibilityFlags: [], bindingCounts: {} }, production: { variables: [], compatibilityFlags: [], bindingCounts: {} } } }
  const button = name => page.getByRole('button', { name, exact: true })
  page.setDefaultTimeout(10000)
  page.on('pageerror', error => errors.push(error.message))
  async function fits() { return page.evaluate(() => document.documentElement.scrollWidth <= innerWidth && [...document.querySelectorAll('dialog[open]')].every(node => node.scrollWidth <= node.clientWidth && node.getBoundingClientRect().left >= 0 && node.getBoundingClientRect().right <= innerWidth)) }
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), endpoint = request.url().split('/api/')[1].split('?')[0]
      let value = {}, status = 200
      if (endpoint === 'auth/state') value = { setupRequired: true }
      else if (endpoint === 'apps/accounts') value = { items: [{ id: 'legacy', name: '测试账号', accountId: '1'.repeat(32), configured: true, revision: 1, source: 'global' }], global: {} }
      else if (endpoint.endsWith('/applications')) value = { items: [{ name: 'site', provider, createdAt: stamp() }], records: [record()], checkedAt: stamp(), stale: false, cacheMiss: false }
      else if (endpoint === 'apps/source-build/updates') {
        upstreamCalls++
        const source = request.postDataJSON().origin
        value = { origin: source, checkedAt: stamp(), attemptedAt: stamp(), retryAfter: new Date(Date.now() + 60000).toISOString(), nextCheckAt: new Date(Date.now() + 21600000).toISOString(), noRelease: false,
          candidates: [{ kind: 'ref', ref: 'main', commit: 'b'.repeat(40), comparison: mode === 'diverged' ? 'diverged' : 'ahead', aheadBy: 2, behindBy: mode === 'diverged' ? 1 : 0 }, { kind: 'release', ref: 'v2', commit: 'c'.repeat(40), comparison: 'behind', aheadBy: 0, behindBy: 1, name: '版本 2', body: '发布说明\n<script>window.upstreamExecuted=true</script>\n' + '很长的发布说明'.repeat(30) }] }
      } else if (endpoint.endsWith('/workers/site/edit')) {
        if (mode === 'conflict') { status = 409; value = { error: { code: 'worker_version_conflict', message: '线上版本与最近上传不一致，请核对云端部署' } } }
        else value = { worker, source: 'export default {}', moduleName: 'index.js', versionId: 'version', deploymentId: 'deployment', fingerprint: 'fp', revision: 1, bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] } }
      } else if (endpoint.endsWith('/workers/site')) value = { worker, record: record(), checkedAt: stamp(), stale: false, cacheMiss: false }
      else if (endpoint.endsWith('/pages/site')) value = { project, record: record(), checkedAt: stamp(), stale: false, cacheMiss: false }
      else if (endpoint.endsWith('/refresh')) value = { taskId: `refresh-${++sequence}`, kind: `apps.${provider === 'workers' ? 'worker' : 'pages'}.refresh`, targetId: 'account:legacy', state: 'succeeded', startedAt: stamp(), result: {} }
      else if (endpoint === 'apps/source-build/status') value = { ready: true, message: '执行器已就绪', image: 'image', wrangler: '4.171.1' }
      else if (endpoint === 'apps/source-build/github') {
        imports++
        const input = request.postDataJSON()
        if (input.repository !== origin.repository || input.ref !== 'b'.repeat(40)) throw Error('selected commit was not pinned in import')
        value = { taskId: `import-${++sequence}`, kind: 'apps.source.github', targetId: 'source-build', state: 'succeeded', startedAt: stamp(), result: { source: { sourceId: 'd'.repeat(64), files: 2, bytes: 42, roots: ['.'], configs: ['wrangler.jsonc'], origin: { ...origin, ref: input.ref, commit: input.ref } } } }
      } else if (endpoint === 'apps/source-build/inspect') value = { params: params(provider), name: 'site', environments: [], review: [], blocked: [] }
      else if (endpoint.endsWith('/resources')) value = { items: [], checkedAt: stamp() }
      else if (request.method() !== 'GET') { cloudWrites++; throw Error('unexpected write ' + endpoint) }
      await route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) })
    })
    async function mount(view = 'list') {
      await page.evaluate(async ({ view, provider, source }) => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, ref } = await import('/node_modules/.vite/deps/vue.js')
        const { default: List } = await import('/src/components/ApplicationsView.vue')
        const { default: Worker } = await import('/src/components/WorkerDetailsDialog.vue')
        const { default: Pages } = await import('/src/components/PagesDetailsDialog.vue')
        const { default: Updates } = await import('/src/components/SourceUpdatesButton.vue')
        const tasks = ref([])
        const changed = task => { if (task) tasks.value = [task, ...tasks.value.filter(item => item.taskId !== task.taskId)] }
        createApp({ render: () => view === 'list' ? h(List, { tasks: tasks.value, onChanged: changed }) : view === 'updates' ? h(Updates, { origin: source, canSelect: true }) : h(provider === 'workers' ? Worker : Pages, { accountId: 'legacy', workerName: 'site', projectName: 'site', tasks: tasks.value, onChanged: changed }) }).mount('#app')
      }, { view, provider, source: { ...origin, commit: 'f'.repeat(40) } })
    }
    await page.goto(baseURL)
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 }); provider = 'workers'; mode = 'ahead'
      await mount()
      await button('上游有更新').waitFor()
      const checkedCalls = upstreamCalls
      await button('上游有更新').click()
      const update = page.getByRole('dialog', { name: 'GitHub 上游更新', exact: true })
      await update.getByText('比来源旧 1 个提交', { exact: true }).waitFor()
      if (await update.locator('script').count() || await page.evaluate(() => window.upstreamExecuted)) throw Error('release notes were executed')
      if (!await fits()) throw Error('upstream dialog overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v050-upstream-${width}.png`, fullPage: true })
      await button('查看应用配置').click()
      await page.getByText('最近源码部署尝试', { exact: true }).click()
      await page.getByRole('dialog', { name: 'Worker：site', exact: true }).getByRole('button', { name: '上游有更新', exact: true }).click()
      await button('选择此提交构建').click()
      let build = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
      await build.getByLabel('分支、Tag 或 Commit', { exact: true }).waitFor()
      if (await build.getByLabel('分支、Tag 或 Commit', { exact: true }).inputValue() !== 'b'.repeat(40)) throw Error('Worker selection was not forwarded')
      if (upstreamCalls !== checkedCalls) throw Error('detail duplicated upstream check')
      const before = imports
      await build.getByRole('button', { name: '导入 GitHub 源码', exact: true }).click()
      await build.getByLabel('构建命令', { exact: true }).waitFor()
      if (imports !== before + 1) throw Error('Worker import not explicit')
      await build.getByRole('button', { name: '关闭', exact: true }).click()
      await page.reload(); await mount(); await button('上游有更新').waitFor()
      if (upstreamCalls !== checkedCalls) throw Error('reload lost cached check')
      provider = 'pages'; await mount('details')
      await page.getByText('最近源码部署尝试', { exact: true }).click()
      await button('上游有更新').click(); await button('选择此提交构建').click()
      build = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
      await build.getByLabel('分支、Tag 或 Commit', { exact: true }).waitFor()
      if (await build.getByLabel('分支、Tag 或 Commit', { exact: true }).inputValue() !== 'b'.repeat(40)) throw Error('Pages selection was not forwarded')
      if (!await fits()) throw Error('build prefill overflow')
      if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v050-prefill-${width}.png`, fullPage: true })
      await build.getByRole('button', { name: '导入 GitHub 源码', exact: true }).click()
      await build.getByLabel('构建命令', { exact: true }).waitFor()
      await build.getByRole('button', { name: '关闭', exact: true }).click()
      await page.getByRole('tab', { name: '项目', exact: true }).click()
      await page.getByRole('tab', { name: '部署', exact: true }).click()
      if (await page.getByRole('dialog', { name: '源码导入与构建', exact: true }).count()) throw Error('switching Pages tabs reopened the consumed selection')
      checks.push({ width, pinnedWorkerAndPagesImport: true, cachedReload: true, noAutomaticBuildOrDeployment: cloudWrites === 0 })
    }
    provider = 'workers'; mode = 'conflict'; await mount('details')
    await page.getByText('最近源码部署尝试', { exact: true }).click(); await button('上游有更新').click(); await button('选择此提交构建').click()
    await page.getByText('线上版本与最近上传不一致，请核对云端部署', { exact: true }).waitFor()
    if (await page.getByRole('dialog', { name: '源码导入与构建', exact: true }).count()) throw Error('active/latest conflict bypassed')
    mode = 'diverged'; await mount('updates'); await button('上游历史有分歧').click()
    if (await button('选择此提交构建').isEnabled()) throw Error('divergence not acknowledged')
    await page.getByLabel('已核对分歧，选择此提交重新构建', { exact: true }).check()
    if (!await button('选择此提交构建').isEnabled()) throw Error('reviewed divergence not selectable')
    if (errors.length || cloudWrites) throw Error(JSON.stringify({ errors, cloudWrites }))
    return { checks, upstreamCalls, imports, activeLatestProtection: true, divergedConfirmation: true, cloudWrites, pageErrors: errors }
  } finally { await context.close() }
}
