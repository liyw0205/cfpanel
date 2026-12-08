export default async function pagesGit(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), calls = [], errors = [], sizes = [];
  view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
  const name = 'fixture-pages', now = new Date().toISOString(), check = (ok, why) => { if (!ok) throw Error(why); };
  const project = { id: 'project-1', name, productionBranch: 'main', source: 'github', domains: [], fingerprint: 'f'.repeat(64), hasFunctions: true, functionsKnown: true,
    build: { command: 'npm run build', root: '/', output: 'dist', caching: true, editable: true, repository: 'fixture/long-repository-name' },
    environments: { production: { variables: [], compatibilityFlags: [], bindingCounts: {} }, preview: { variables: [], compatibilityFlags: [], bindingCounts: {} } } };
  let record = { name, profileId: 'legacy', provider: 'pages', accountId: 'a'.repeat(32), ownership: 'adopted', status: 'ready', revision: 1, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
  let sequence = 0, queued = true, mode = 'normal', buildMiss = true, historyMiss = true, logsMiss = true, tasks = [], historyPage = 1, historyEnvironment = '';
  const deployment = () => ({ id: `deployment-${historyPage}-${historyEnvironment || 'all'}`, environment: 'preview', created_on: now, url: 'https://fixture.pages.dev', latest_stage: { name: 'build', status: 'active' }, deployment_trigger: { metadata: { branch: 'feature/very-long-branch-name-for-responsive-checking', commit_hash: 'a'.repeat(40), commit_message: 'fixture commit' } } });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = await view.evaluate(raw => new URL(raw).pathname.split('/api/')[1], request.url());
    const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) });
    if (request.method() === 'GET') {
      if (path.endsWith('/build')) return send(buildMiss ? { record, cacheMiss: true, stale: true } : { project, record, checkedAt: now, cacheMiss: false, stale: false });
      if (path.endsWith('/deployments')) return send({ items: historyMiss ? [] : [deployment()], page: historyPage, environment: historyEnvironment, hasNext: historyPage < 2, checkedAt: now, cacheMiss: historyMiss, stale: false });
      if (path.endsWith('/logs')) return send({ deploymentId: deployment().id, deployment: { ...deployment(), latest_stage: { name: 'deploy', status: 'success' } }, data: logsMiss ? [] : [{ ts: now, line: '[REDACTED] <script>window.fixtureInjected=true</script> build completed' }], total: 1, truncated: false, cacheMiss: logsMiss, stale: false });
      if (path.endsWith(`/${name}`)) return send({ project, record, checkedAt: now, cacheMiss: false, stale: false });
      throw Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON(); calls.push({ path, body });
    let state = 'succeeded', result = { name }, kind = 'apps.pages.refresh';
    if (path.endsWith('/build')) {
      check(body.confirmName === name && body.fingerprint === project.fingerprint && body.revision === record.revision, 'Missing build identity confirmation');
      check(body.environment === 'production' && !body.variables && !body.resources, 'Build rewrote environment inputs');
      kind = 'apps.pages.build.save'; record = { ...record, revision: record.revision + 1 };
      if (mode === 'unknown') { record.pagesConfigIntent = { environment: 'production', buildWrite: true, secretWrite: false, taskId: 'pending' }; state = 'partial'; result.verifyRequired = true; }
      else { Object.assign(project.build, body.build); result.buildSaved = true; result.configSaved = true; result.requiresDeployment = true; if (queued) state = 'queued'; }
    } else if (path.endsWith('/build/acknowledge')) {
      kind = 'apps.pages.build.acknowledge'; check(body.confirmName === name && body.revision === record.revision, 'Missing build acknowledgement'); delete record.pagesConfigIntent; record.revision++;
    } else if (path.endsWith('/deployments/refresh')) {
      kind = 'apps.pages.deployments.refresh';
      if (mode === 'history-failed') state = 'failed';
      else { historyMiss = false; historyPage = body.page; historyEnvironment = body.environment; }
    } else if (path.endsWith('/logs/refresh')) { kind = 'apps.pages.logs.refresh'; if (mode === 'logs-failed') state = 'failed'; else logsMiss = false; }
    else if (path.endsWith('/refresh')) { if (mode === 'refresh-failed') state = 'failed'; else buildMiss = false; }
    else throw Error(`Unexpected mutation ${path}`);
    const task = { taskId: String(++sequence).padStart(24, '0'), kind, targetId: 'account:legacy', state, result, startedAt: new Date().toISOString(), automatic: body.automatic, ...(state === 'failed' ? { error: 'fixture historical error' } : {}) };
    tasks = [task, ...tasks]; return send(task, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  try {
    await view.clock.install();
    await view.goto(`${baseURL}/`);
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
      const { default: Toast } = await import('/src/components/ToastHost.vue');
      const state = reactive({ tasks: [] }); window.__pagesGitState = state;
      createApp({ render: () => [h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; } }), h(Toast)] }).mount('#app');
    }, name);
    check(await view.getByRole('tab', { name: '部署', exact: true }).isDisabled(), 'Git project accepted direct upload');
    mode = 'refresh-failed';
    await view.getByRole('tab', { name: '构建', exact: true }).click();
    await view.getByText('构建设置暂未更新，草稿已保留；详情见日志。', { exact: true }).waitFor();
    check(calls.length === 1 && calls[0].body.automatic, 'Build cache miss not loaded automatically');
    await view.clock.fastForward(45000);
    check(calls.length === 1, 'Failed initial build refresh retried continuously');
    mode = 'normal';
    await view.getByRole('button', { name: '重新读取构建设置', exact: true }).click();
    await view.getByLabel('构建命令', { exact: true }).waitFor();
    await view.getByLabel('构建命令', { exact: true }).fill('npm run generate');
    await view.getByLabel('构建输出目录', { exact: true }).fill('out');
    await view.getByLabel('启用构建缓存', { exact: true }).uncheck();
    check(await view.getByRole('button', { name: '保存构建设置', exact: true }).isDisabled(), 'Build save lacks name confirmation');
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }));
      check(size.scroll <= size.width, `Build overflow at ${width}`); sizes.push(size);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v028-pages-build-${width}.png` });
    }
    await view.getByLabel('输入完整项目名称确认构建设置', { exact: true }).fill(name);
    await view.getByRole('button', { name: '保存构建设置', exact: true }).click();
    await view.waitForFunction(() => window.__pagesGitState.tasks[0]?.state === 'queued');
    check(await view.getByRole('tab', { name: '配置', exact: true }).isDisabled(), 'Queued build did not lock configuration');
    const save = calls.find(item => item.path.endsWith('/build'));
    check(save.body.build.command === 'npm run generate' && save.body.build.output === 'out' && save.body.build.caching === false && save.body.build.root === undefined, 'Build draft submitted unrelated settings');
    tasks[0] = { ...tasks[0], state: 'succeeded' };
    await view.evaluate(tasks => { window.__pagesGitState.tasks = tasks; }, tasks);
    await view.getByText('构建设置已保存，下一次构建生效；当前部署未改变。', { exact: true }).waitFor();
    queued = false; mode = 'refresh-failed';
    await view.getByLabel('构建命令', { exact: true }).fill('retained-draft');
    await view.getByRole('button', { name: '重新读取构建设置', exact: true }).click();
    await view.getByText('构建设置暂未更新，草稿已保留；详情见日志。', { exact: true }).waitFor();
    check(await view.getByLabel('构建命令', { exact: true }).inputValue() === 'retained-draft', 'Failed read erased build draft');
    mode = 'normal'; await view.getByRole('button', { name: '重新读取构建设置', exact: true }).click();
    await view.getByText('构建设置暂未更新，草稿已保留；详情见日志。', { exact: true }).waitFor({ state: 'hidden' });
    mode = 'unknown'; await view.getByLabel('构建命令', { exact: true }).fill('unconfirmed-build');
    await view.getByLabel('输入完整项目名称确认构建设置', { exact: true }).fill(name);
    await view.getByRole('button', { name: '保存构建设置', exact: true }).click();
    await view.getByText('构建设置仍待核验，不会重新提交变更。', { exact: true }).waitFor();
    check(await view.getByLabel('构建命令', { exact: true }).isDisabled(), 'Unknown build remains writable');
    const count = calls.filter(item => item.path.endsWith('/build')).length;
    mode = 'normal'; await view.getByRole('button', { name: '重新读取构建设置', exact: true }).click();
    check(calls.filter(item => item.path.endsWith('/build')).length === count, 'Build refresh replayed mutation');
    await view.getByRole('button', { name: '核对并接受当前设置', exact: true }).click();
    await view.getByLabel('已核对远端设置，接受当前状态，不重新提交变更', { exact: true }).check();
    await view.getByLabel('输入 Pages 名称确认', { exact: true }).fill(name);
    await view.getByRole('button', { name: '确认当前构建设置', exact: true }).click();
    await view.getByText('构建设置仍待核验，不会重新提交变更。', { exact: true }).waitFor({ state: 'hidden' });
    await view.getByRole('tab', { name: '部署记录', exact: true }).click();
    await view.getByRole('button', { name: '查看 deployment-1-all 构建日志', exact: true }).waitFor();
    check(calls.find(item => item.path.endsWith('/deployments/refresh')).body.automatic, 'History not automatically read');
    await view.getByRole('button', { name: '下一页部署', exact: true }).click();
    await view.getByText('第 2 页', { exact: true }).waitFor();
    mode = 'history-failed'; await view.getByRole('group', { name: '部署记录环境' }).getByRole('button', { name: '生产', exact: true }).click();
    await view.getByText('部署记录暂未更新，已有列表保留；详情见日志。', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '查看 deployment-2-all 构建日志', exact: true }).count() === 1, 'Failed history read erased list');
    check(await view.getByRole('group', { name: '部署记录环境' }).getByRole('button', { name: '全部', exact: true }).getAttribute('aria-pressed') === 'true', 'Failed filter mislabeled old list');
    mode = 'normal'; await view.getByRole('group', { name: '部署记录环境' }).getByRole('button', { name: '预览', exact: true }).click();
    await view.getByRole('button', { name: '查看 deployment-1-preview 构建日志', exact: true }).waitFor();
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `History overflow at ${width}`);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v028-pages-history-${width}.png` });
    }
    await view.getByRole('button', { name: '查看 deployment-1-preview 构建日志', exact: true }).click();
    await view.getByLabel('构建日志内容', { exact: true }).waitFor();
    check(await view.evaluate(() => !window.fixtureInjected), 'Build output executed as HTML');
    mode = 'logs-failed'; await view.getByRole('button', { name: '刷新构建日志', exact: true }).click();
    await view.getByText('构建日志暂未更新，已读取内容保留；详情见应用日志。', { exact: true }).waitFor();
    check(await view.getByLabel('构建日志内容', { exact: true }).textContent() !== '', 'Failed log read erased output');
    mode = 'normal'; await view.getByRole('button', { name: '刷新构建日志', exact: true }).click();
    await view.getByText('构建日志暂未更新，已读取内容保留；详情见应用日志。', { exact: true }).waitFor({ state: 'hidden' });
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), `Log overflow at ${width}`);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v028-pages-logs-${width}.png` });
    }
    check(await view.locator('.error-notice').count() === 0, 'Raw errors remain on the page');
    let pollingCount = calls.length;
    await view.clock.fastForward(45000);
    check(calls.length === pollingCount, 'Terminal deployment continued polling logs');
    await view.getByRole('dialog').last().getByRole('button', { name: '关闭', exact: true }).click();
    await view.evaluate(() => { window.__pagesHidden = true; Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => window.__pagesHidden ? 'hidden' : 'visible' }); });
    pollingCount = calls.length;
    await view.clock.fastForward(45000);
    check(calls.length === pollingCount, 'Hidden Pages history continued polling');
    await view.evaluate(() => { window.__pagesHidden = false; });
    const automaticResponse = view.waitForResponse(response => response.url().endsWith('/deployments/refresh') && response.request().postDataJSON().automatic === true);
    await view.clock.fastForward(45000);
    await automaticResponse;
    check(calls.length > pollingCount && calls.at(-1).body.automatic, 'Visible active deployment did not poll');
    check(errors.length === 0, errors.join('\n'));
    return { actions: calls.map(item => item.path.split('/').slice(-2).join('/')), sizes, errors };
  } finally { await context.close(); }
}
