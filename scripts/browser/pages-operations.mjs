export default async function pagesOperations(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1280, height: 900 } });
  const view = await context.newPage(), calls = [], errors = [], sizes = [];
  view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
  const name = 'fixture-pages', now = new Date().toISOString(), check = (ok, why) => { if (!ok) throw Error(why); };
  const deploy = (id, env, branch, status) => ({ id, environment: env, created_on: now, url: 'https://fixture.pages.dev', latest_stage: { name: 'deploy', status }, deployment_trigger: { metadata: { branch, commit_hash: 'b'.repeat(40) } } });
  const current = deploy('current-production', 'production', 'main', 'success');
  const previous = deploy('older-production', 'production', 'main', 'success');
  const failed = deploy('failed-preview', 'preview', 'feature', 'failure');
  const project = { id: 'project-1', name, productionBranch: 'main', source: 'github', domains: [], fingerprint: 'f'.repeat(64), hasFunctions: true, functionsKnown: true, deployment: current,
    environments: { production: { variables: [], compatibilityFlags: [], bindingCounts: {} }, preview: { variables: [], compatibilityFlags: [], bindingCounts: {} } } };
  let record = { name, profileId: 'legacy', provider: 'pages', accountId: 'a'.repeat(32), ownership: 'adopted', status: 'ready', revision: 1, pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } };
  let seq = 0, mode = 'queued', tasks = [], items = [current, previous, failed], accepted;
  await view.route('**/api/**', async route => {
    const request = route.request(), path = await view.evaluate(raw => new URL(raw).pathname.split('/api/')[1], request.url());
    const send = (value, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(value) });
    if (request.method() === 'GET') {
      if (path.endsWith('/deployments')) return send({ items, page: 1, environment: '', hasNext: false, checkedAt: now, cacheMiss: false, stale: false });
      if (path.endsWith(`/${name}`)) return send({ project, record, deployment: accepted, checkedAt: now, cacheMiss: false, stale: false });
      throw Error(`Unexpected GET ${path}`);
    }
    const body = request.postDataJSON(); calls.push({ path, body });
    let state = 'succeeded', result = { name }, kind = 'apps.pages.refresh';
    if (path.endsWith('/operation')) {
      check(body.confirmName === name && body.fingerprint === project.fingerprint && body.revision === record.revision, 'Operation missing name or identity');
      kind = `apps.pages.operation.${body.action}`;
      if (mode === 'http-failed') return send({ error: { code: 'cloudflare_api', message: 'fixture failed request' } }, 503);
      if (mode === 'unknown') {
        record = { ...record, revision: record.revision + 1, status: 'unknown', pages: { kind: 'operation', action: body.action, branch: body.branch, environment: body.environment, projectId: project.id, productionBranch: 'main' } };
        state = 'partial'; result.verifyRequired = true; accepted = undefined;
      } else {
        accepted = body.action === 'rollback' ? previous : deploy(`new-${seq}`, body.environment, body.branch, 'active');
        accepted.latest_stage = body.action === 'rollback' ? { name: 'deploy', status: 'success' } : { name: 'build', status: 'active' };
        record = { ...record, revision: record.revision + 1, status: body.action === 'rollback' ? 'ready' : 'deploying', pages: { ...record.pages, kind: 'operation', action: body.action, deploymentId: accepted.id, branch: body.branch, environment: body.environment } };
        if (body.action === 'rollback') project.deployment = previous;
        else items = [accepted, ...items];
        result.deploymentSubmitted = true; result.deploymentVerified = body.action === 'rollback';
        if (mode === 'queued') state = 'queued';
      }
    } else if (path.endsWith('/deployments/refresh')) kind = 'apps.pages.deployments.refresh';
    else if (path.endsWith('/adopt')) { check(body.acknowledge && body.confirmName === name, 'Uncertain operation not acknowledged'); record = { ...record, revision: record.revision + 1, status: 'ready', pages: { kind: 'adopt', projectId: project.id, productionBranch: 'main' } }; kind = 'apps.pages.adopt'; }
    else if (path.endsWith('/refresh')) {
      if (mode === 'completed' && accepted) { record = { ...record, status: 'ready', revision: record.revision + 1 }; accepted.latest_stage = { name: 'deploy', status: 'success' }; }
    } else throw Error(`Unexpected mutation ${path}`);
    const task = { taskId: String(++seq).padStart(24, '0'), kind, targetId: 'account:legacy', state, result, automatic: body.automatic, startedAt: new Date().toISOString() };
    tasks = [task, ...tasks]; return send(task, 202);
  });
  await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
  try {
    await view.clock.install(); await view.goto(`${baseURL}/`);
    await view.evaluate(async name => {
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/PagesDetailsDialog.vue');
      const state = reactive({ tasks: [] }); window.__pagesOperations = state;
      createApp({ render: () => h(Pane, { accountId: 'legacy', projectName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; } }) }).mount('#app');
    }, name);
    await view.getByRole('tab', { name: '部署记录', exact: true }).click();
    await view.getByRole('button', { name: '回滚到 older-production', exact: true }).waitFor();
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      const layout = await view.evaluate(() => {
        const buttons = [...document.querySelectorAll('.row-actions')][1]?.children;
        const first = buttons?.[0]?.getBoundingClientRect(), second = buttons?.[1]?.getBoundingClientRect();
        return { fits: document.documentElement.scrollWidth <= innerWidth, paired: first && second && first.y === second.y && first.right <= second.x };
      });
      check(layout.fits && layout.paired, `History actions not paired at ${width}`);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v029-pages-history-${width}.png` });
    }
    await view.getByRole('button', { name: '部署 Git 分支', exact: true }).click();
    await view.getByLabel('Git 分支', { exact: true }).fill('feature');
    const dialog = () => view.getByRole('dialog').last();
    check(await dialog().getByRole('button', { name: '部署 Git 分支', exact: true }).isDisabled(), 'Name confirmation not required');
    for (const width of [1280, 390]) {
      await view.setViewportSize({ width, height: 900 });
      const size = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth }));
      check(size.scroll <= size.width, `Operation overflow ${width}`); sizes.push(size);
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v029-pages-trigger-${width}.png` });
    }
    mode = 'http-failed'; await view.getByLabel('输入完整项目名称确认', { exact: true }).fill(name);
    await dialog().getByRole('button', { name: '部署 Git 分支', exact: true }).click();
    await view.waitForFunction(() => !document.querySelector('form button.primary').disabled);
    check(await view.getByLabel('Git 分支', { exact: true }).inputValue() === 'feature', 'HTTP failure erased branch');
    mode = 'queued'; await dialog().getByRole('button', { name: '部署 Git 分支', exact: true }).click();
    await view.waitForFunction(() => window.__pagesOperations.tasks[0]?.state === 'queued');
    check(await view.getByRole('tab', { name: '配置', exact: true }).isDisabled(), 'Queued operation did not lock tabs');
    tasks[0] = { ...tasks[0], state: 'succeeded' };
    await view.evaluate(tasks => { window.__pagesOperations.tasks = tasks; }, tasks);
    await view.getByText('云端部署尚未完成核验，可刷新查看进度。', { exact: true }).waitFor();
    await view.getByText(accepted.id, { exact: true }).waitFor();
    await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.getAttribute('aria-label') === '刷新部署记录').disabled);
    const historyRefreshes = calls.filter(item => item.path.endsWith('/deployments/refresh')).length;
    await view.evaluate(tasks => { window.__pagesOperations.tasks = tasks.map(task => ({ ...task })); }, tasks);
    await view.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    check(calls.filter(item => item.path.endsWith('/deployments/refresh')).length === historyRefreshes, 'Repeated terminal task refreshed history again');
    check(await view.getByRole('button', { name: '部署 Git 分支', exact: true }).isDisabled(), 'Ongoing cloud build permitted replay');
    const operationCount = calls.filter(item => item.path.endsWith('/operation')).length;
    await view.getByRole('button', { name: '核验部署', exact: true }).click();
    await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.getAttribute('aria-label') === '刷新部署记录').disabled);
    mode = 'completed';
    for (let tick = 0; tick < 5; tick++) {
      await view.clock.runFor(15000);
      await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.getAttribute('aria-label') === '刷新部署记录').disabled);
    }
    await view.getByRole('button', { name: '部署 Git 分支', exact: true }).waitFor({ state: 'visible' });
    await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent === '部署 Git 分支').disabled);
    check(calls.filter(item => item.path.endsWith('/operation')).length === operationCount, 'Manual or automatic verification replayed operation');
    check(calls.some(item => item.path.endsWith('/refresh') && !item.path.endsWith('/deployments/refresh') && item.body.automatic), 'Visible pending operation did not refresh automatically');
    await view.getByRole('button', { name: '重试 failed-preview 部署', exact: true }).click();
    await view.getByText('重新构建所选提交。当前构建设置和环境配置可能与原部署不同。', { exact: true }).waitFor();
    await view.getByLabel('输入完整项目名称确认', { exact: true }).fill(name);
    mode = 'unknown'; await dialog().getByRole('button', { name: '重试部署', exact: true }).click();
    await view.getByText('提交结果待核验，不会重复提交；可在项目页核对并接受当前状态。', { exact: true }).waitFor();
    const retry = calls.findLast(item => item.path.endsWith('/operation'));
    check(retry.body.action === 'retry' && retry.body.targetDeploymentId === failed.id && retry.body.commitHash === 'b'.repeat(40), 'Retry did not identify target');
    await view.getByRole('tab', { name: '项目', exact: true }).click();
    await view.getByLabel('已核对远端状态，接受当前状态并解除本地待核验保护', { exact: true }).check();
    await view.getByLabel('输入完整名称确认接管', { exact: true }).fill(name);
    await view.getByRole('button', { name: '接受当前状态', exact: true }).click();
    await view.getByRole('tab', { name: '部署记录', exact: true }).click();
    mode = 'normal'; await view.getByRole('button', { name: '回滚到 older-production', exact: true }).click();
    await view.getByText('生产入口将切换到此成功部署。项目配置及 KV、D1、R2 中的数据不会回滚。', { exact: true }).waitFor();
    for (const width of [1280, 390]) { await view.setViewportSize({ width, height: 900 }); if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v029-pages-rollback-${width}.png` }); check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'Rollback overflow'); }
    await view.getByLabel('输入完整项目名称确认', { exact: true }).fill(name);
    await dialog().getByRole('button', { name: '回滚生产部署', exact: true }).click();
    await view.getByRole('button', { name: '回滚到 older-production', exact: true }).waitFor({ state: 'hidden' });
    check(!calls.some(call => call.body.action === 'cancel' || call.body.action === 'delete'), 'Cancellation guessed as DELETE');
    check(errors.length === 0, errors.join('\n'));
    return { actions: calls.map(item => item.body.action || item.path.split('/').at(-1)), sizes, errors };
  } finally { await context.close(); }
}
