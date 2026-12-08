export default async function sourceBuild(browserPage, { baseURL = 'http://127.0.0.1:19249', screenshotDir } = {}) {
  const context = await browserPage.context().browser().newContext()
  const page = await context.newPage(), errors = [], checks = [], fixture = { sequence: 0, writes: 0, target: 'workers', mode: 'success', result: null }
  page.setDefaultTimeout(8000)
  page.on('pageerror', error => errors.push(error.message))
  try {
    await page.route('**/api/**', async route => {
      const request = route.request(), endpoint = request.url().split('/api/')[1].split('?')[0]
      let result = {}
      if (endpoint === 'auth/state') result = { setupRequired: true }
      else if (endpoint === 'apps/source-build/status') result = { ready: fixture.mode !== 'unavailable', message: fixture.mode === 'unavailable' ? '独立构建执行器未就绪' : '独立构建执行器已就绪', image: 'sha256:' + 'a'.repeat(64), wrangler: '4.171.1' }
      else if (endpoint === 'apps/source-build/import') result = { sourceId: 'a'.repeat(64), files: 3, bytes: 1234, roots: ['.', 'repo'], configs: ['repo/wrangler.jsonc'] }
      else if (endpoint === 'apps/source-build/inspect') result = { params: { ...request.postDataJSON(), command: 'npm run build', install: true, entry: 'src/index.ts', output: 'dist', compatibilityDate: '2026-01-01', compatibilityFlags: ['nodejs_compat'] }, name: 'source-fixture', environments: ['staging'], review: ['kv_namespaces：未自动应用到部署配置，请在部署前单独核对'], blocked: [] }
      else if (endpoint === 'apps/source-build/build') {
        const params = request.postDataJSON(), taskId = (++fixture.sequence).toString(16).padStart(24, '0')
        const receipt = { buildId: taskId, params, image: 'sha256:'+'a'.repeat(64), wrangler: '4.171.1', artifactSha256: 'b'.repeat(64), createdAt: new Date().toISOString(), review: ['kv_namespaces：部署前单独配置'] }
        fixture.result = { receipt, ...(params.target === 'workers' ? { bundle: { mainModule: 'index.js', modules: [{ name: 'index.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] } } : { artifact: { files: [{ name: 'index.html', content: 'PGgxPmJ1aWx0PC9oMT4=' }] } }) }
        result = { taskId, kind: 'apps.source.build', targetId: 'source-build', state: fixture.mode === 'failed' ? 'failed' : 'succeeded', startedAt: new Date().toISOString(), result: fixture.mode === 'failed' ? { deployed: false } : { sourceBuild: receipt, artifactReady: true, deployed: false }, error: fixture.mode === 'failed' ? 'fixture compiler failed' : undefined }
        if (fixture.mode === 'early') {
          await page.evaluate(task => window.fixtureBuildState.tasks = [task, ...window.fixtureBuildState.tasks], result)
          result = { ...result, state: 'queued', result: undefined }
        } else if (fixture.mode === 'cancel') {
          result = { ...result, state: 'running', phase: 'building_source_container', canCancel: true, result: { sourceBuild: receipt, deployed: false } }
        }
      } else if (/^tasks\/[^/]+\/cancel$/.test(endpoint)) {
        await page.evaluate(taskId => {
          window.fixtureBuildState.tasks = window.fixtureBuildState.tasks.map(task => task.taskId === taskId ? { ...task, state: 'cancelled', canCancel: false, result: { deployed: false } } : task)
        }, endpoint.split('/')[1])
        result = { ok: true }
      } else if (endpoint.startsWith('apps/source-build/results/')) result = fixture.result
      else if (request.method() !== 'GET') fixture.writes++
      await route.fulfill({ status: endpoint === 'apps/source-build/build' ? 202 : 200, contentType: 'application/json', body: JSON.stringify(result) })
    })
    await page.goto(baseURL)
    async function mount(target) {
      fixture.target = target
      await page.evaluate(async target => {
        document.getElementById('app').__vue_app__?.unmount()
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js')
        const { default: Worker } = await import('/src/components/WorkerCreateDialog.vue')
        const { default: Pages } = await import('/src/components/PagesArtifactInput.vue')
        const state = reactive({ tasks: [], artifact: { files: [] }, busy: false })
        window.fixtureBuildState = state
        const changed = task => {
          if (!task) return
          const known = state.tasks.find(item => item.taskId === task.taskId)
          state.tasks = [known && !['queued', 'running'].includes(known.state) ? known : task, ...state.tasks.filter(item => item.taskId !== task.taskId)]
        }
        createApp({ render() { return target === 'workers' ? h(Worker, { accountId: 'legacy', tasks: state.tasks, onChanged: changed }) : h(Pages, { tasks: state.tasks, modelValue: state.artifact, disabled: state.busy, onBusy: busy => state.busy = busy, 'onUpdate:modelValue': artifact => state.artifact = artifact, onChanged: changed }) } }).mount('#app')
      }, target)
      if (target === 'workers') await page.getByRole('tab', { name: '多模块产物', exact: true }).click()
      await page.getByRole('button', { name: '源码构建', exact: true }).click()
      await page.getByRole('button', { name: '重新检查构建执行器', exact: true }).waitFor()
      const dialog = page.getByRole('dialog', { name: '源码导入与构建', exact: true })
      await dialog.locator('input[type=file]').evaluate(input => { const data = new DataTransfer(); data.items.add(new File(['PK-fixture'], 'source.zip', { type: 'application/zip' })); input.files = data.files; input.dispatchEvent(new Event('change', { bubbles: true })) })
      await dialog.getByLabel('构建命令', { exact: true }).waitFor()
      return dialog
    }
    for (const width of [1280, 390]) {
      await page.setViewportSize({ width, height: 900 })
      for (const target of ['workers', 'pages']) {
        fixture.mode = target === 'workers' ? 'early' : 'success'
        const dialog = await mount(target)
        if (await dialog.getByLabel('项目根目录', { exact: true }).inputValue() !== 'repo') throw Error('archive wrapper root not detected')
        if (screenshotDir) await page.screenshot({ path: `${screenshotDir}/v039-source-${target}-${width}.png`, fullPage: true })
        await dialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
        const accept = dialog.getByRole('button', { name: target === 'workers' ? '载入产物与兼容配置' : '载入产物', exact: true })
        await accept.waitFor()
        if (await accept.isEnabled()) throw Error('unreviewed config was loadable')
        await dialog.getByLabel('已核对这些差异，部署前单独配置', { exact: true }).check()
        await accept.click(); await dialog.waitFor({ state: 'detached' })
        if (target === 'workers') {
          if (await page.getByLabel('兼容日期', { exact: true }).inputValue() !== '2026-01-01') throw Error('Worker compatibility was not loaded')
          if (await page.getByLabel(/^入口模块/).inputValue() !== 'index.js') throw Error('Worker entry was not loaded')
        } else if (await page.evaluate(() => window.fixtureBuildState.artifact.files.length) !== 1) throw Error('Pages artifact not loaded')
        if (!await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)) throw Error('viewport overflow')
        checks.push({ width, target, configReview: true, noAutomaticDeployment: fixture.writes === 0 })
      }
    }
    fixture.mode = 'failed'
    const dialog = await mount('workers')
    await dialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
    await page.waitForFunction(() => window.fixtureBuildState.tasks.some(task => task.state === 'failed'))
    if (await dialog.getByRole('button', { name: '载入产物与兼容配置', exact: true }).count()) throw Error('failed build yielded artifact')
    fixture.mode = 'success'
    await dialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
    await dialog.getByRole('button', { name: '载入产物与兼容配置', exact: true }).waitFor()
    fixture.mode = 'cancel'
    const cancelDialog = await mount('pages')
    await cancelDialog.getByRole('button', { name: '开始独立构建', exact: true }).click()
    await cancelDialog.getByRole('button', { name: '取消构建', exact: true }).click()
    await page.waitForFunction(() => window.fixtureBuildState.tasks.some(task => task.state === 'cancelled'))
    if (await cancelDialog.getByRole('button', { name: '载入产物', exact: true }).count()) throw Error('cancelled build yielded artifact')
    await page.waitForFunction(() => [...document.querySelectorAll('dialog button, [role=dialog] button')].some(button => button.textContent.includes('开始独立构建') && !button.disabled))
    fixture.mode = 'unavailable'
    const unavailableDialog = await mount('workers')
    await unavailableDialog.getByText('独立构建执行器未就绪', { exact: true }).waitFor()
    if (await unavailableDialog.getByRole('button', { name: '开始独立构建', exact: true }).isEnabled()) throw Error('unavailable executor allowed build')
    if (fixture.writes || errors.length) throw Error(JSON.stringify({ writes: fixture.writes, errors }))
    return { checks, retryAfterFailure: true, cancellation: true, unavailableExecutor: true, pageErrors: errors, cloudWrites: fixture.writes }
  } finally { await context.close() }
}
