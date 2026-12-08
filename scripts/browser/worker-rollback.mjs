export default async function workerRollback(page, { baseURL = 'http://127.0.0.1:25457', screenshotDir } = {}) {
  const outcomes = [];
  for (const width of [1280, 390]) {
    const context = await page.context().browser().newContext({ viewport: { width, height: 900 } });
    const view = await context.newPage(), errors = [], writes = [];
    view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
    const now = new Date().toISOString(), name = 'rollback-worker', tag = 'a'.repeat(32);
    let record, items, mode = 'success', sequence = 0, failedRead = false;
    const reset = () => {
      record = { profileId: 'legacy', accountId: tag, provider: 'workers', name, ownership: 'adopted', status: 'ready', revision: 1, fingerprint: 'f'.repeat(64) };
      items = [{ id: 'deployment-new', created_on: now, versions: [{ version_id: 'version-new', percentage: 100 }] }, { id: 'deployment-old', created_on: now, versions: [{ version_id: 'version-old', percentage: 100 }] }];
    };
    reset();
    const check = (ok, message) => { if (!ok) throw Error(message); };
    await view.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
      const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
      if (request.method() === 'GET') {
        if (path.endsWith('/deployments')) {
          if (failedRead) { failedRead = false; return send({ error: { code: 'worker_resources_incomplete', message: '本次读取未完成' } }, 502); }
          return send({ items, record, workerTag: mode === 'replaced' ? 'b'.repeat(32) : tag, fingerprint: 'e'.repeat(64), latestVersionId: 'version-new', checkedAt: now });
        }
        if (path.endsWith(`/workers/${name}`)) return send({ record, worker: { name, tag, etag: 'etag', bindings: [], fingerprint: 'f'.repeat(64), hasModules: true, hasAssets: true }, checkedAt: now });
        if (path.endsWith('/history')) return send({ items: [], limit: 10 });
        throw Error(`Unexpected GET ${path}`);
      }
      const body = request.postDataJSON(), action = path.split('/').at(-1);
      let result = {}, state = 'succeeded', kind = path.includes('/deployments/') ? `apps.worker.deployments.${action}` : 'apps.worker.refresh';
      if (action === 'rollback') {
        check(body.confirmName === name && body.targetVersionId === 'version-old' && body.revision === record.revision, 'Wrong rollback name/version/revision');
        writes.push(body.confirmSecrets ? 'force' : 'rollback'); record.revision++;
        if (mode === 'secrets') {
          check(!body.confirmSecrets, 'First secret failure automatically forced');
          record.rollback = { status: 'rejected', workerTag: tag, targetVersionId: 'version-old', requiresSecrets: true }; state = 'failed'; result = { requiresSecretsConfirmation: true };
        } else if (mode === 'lost' || mode === 'replaced') {
          record.rollback = { status: 'unknown', workerTag: tag, targetVersionId: 'version-old', requiresSecrets: false }; state = 'partial'; result = { verifyRequired: true };
        } else {
          if (mode === 'force') check(body.confirmSecrets, 'Explicit secret confirmation missing');
          record.rollback = { status: 'verified', workerTag: tag, targetVersionId: 'version-old', resultDeploymentId: 'deployment-rollback', requiresSecrets: false };
          items = [{ id: 'deployment-rollback', created_on: now, versions: [{ version_id: 'version-old', percentage: 100 }] }, ...items]; result = { deploymentVerified: true };
          if (mode === 'queued') state = 'queued';
        }
      } else if (action === 'refresh') {
        if (mode === 'verify' && record.rollback?.status === 'unknown') { record.rollback.status = 'verified'; record.rollback.resultDeploymentId = 'deployment-rollback'; record.revision++; items = [{ id: 'deployment-rollback', versions: [{ version_id: 'version-old', percentage: 100 }] }, ...items]; }
      } else if (action === 'acknowledge') {
        check(body.confirmName === name && !body.targetVersionId && !body.confirmSecrets, 'Unsafe local acknowledgement');
        record.rollback.status = 'acknowledged'; record.revision++; result = { remoteChanged: false };
      } else throw Error(`Unexpected mutation ${path}`);
      const task = { taskId: String(++sequence).padStart(24, '0'), kind, state, targetId: 'account:legacy', startedAt: now, finishedAt: now, result };
      if (mode === 'early' && action === 'rollback') {
        await view.evaluate(task => { window.__rollback.tasks = [task, ...window.__rollback.tasks]; }, task);
        return send({ ...task, state: 'queued' }, 202);
      }
      return send(task, 202);
    });
    await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
    const mount = async () => {
      await view.evaluate(async name => {
        document.getElementById('app').__vue_app__?.unmount();
        const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
        const { default: Pane } = await import('/src/components/WorkerDetailsDialog.vue');
        const state = reactive({ tasks: [], closed: false }); window.__rollback = state;
        createApp({ render: () => h(Pane, { accountId: 'legacy', workerName: name, tasks: state.tasks, onChanged: task => {
          if (!task) return;
          const current = state.tasks.find(item => item.taskId === task.taskId);
          const latest = current && !['queued', 'running'].includes(current.state) ? current : task;
          state.tasks = [latest, ...state.tasks.filter(item => item.taskId !== task.taskId)];
        }, onClose: () => { state.closed = true; } }) }).mount('#app');
      }, name);
      if (record.rollback?.status !== 'unknown') await view.getByRole('tab', { name: '云端部署', exact: true }).click();
      await view.getByText('deployment-old', { exact: true }).waitFor();
    };
    const select = async () => {
      await view.getByRole('button', { name: '回滚至 version-old', exact: true }).first().click();
      const confirm = view.getByRole('button', { name: '确认回滚版本', exact: true });
      check(await confirm.isDisabled(), 'Empty name enabled rollback');
      await view.getByLabel('输入完整名称确认回滚', { exact: true }).fill('wrong');
      check(await confirm.isDisabled(), 'Wrong name enabled rollback');
      await view.getByLabel('输入完整名称确认回滚', { exact: true }).fill(name);
    };
    try {
      await view.goto(`${baseURL}/`); await mount();
      check(await view.getByRole('button', { name: '回滚至 version-new', exact: true }).isDisabled(), 'Current 100% version can be replayed');
      mode = 'secrets'; await select(); await view.getByRole('button', { name: '确认回滚版本', exact: true }).click();
      await view.getByRole('checkbox', { name: '已核对 Secret 变化，仍要强制回滚', exact: true }).waitFor();
      check(writes.join(',') === 'rollback', 'Secret refusal auto-retried');
      check(await view.getByRole('button', { name: '确认强制回滚', exact: true }).isDisabled(), 'Secret force not gated');
      await view.getByRole('checkbox', { name: '已核对 Secret 变化，仍要强制回滚', exact: true }).check(); mode = 'force';
      await view.getByRole('button', { name: '确认强制回滚', exact: true }).click();
      await view.getByText('最近回滚已核验：', { exact: false }).waitFor();
      check(writes.join(',') === 'rollback,force', 'Forced rollback did not require second submission');
      await view.getByText('当前部署不是最新上传版本的完整流量部署', { exact: false }).waitFor();
      check(!await view.evaluate(() => window.__rollback.closed), 'Rollback hid verification by closing dialog');
      const metrics = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width }));
      check(metrics.scroll <= width + 1 && metrics.dialog <= width, 'Rollback UI overflows viewport');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v036-worker-rollback-${width}.png` });
      reset(); mode = 'queued'; await mount(); await select(); await view.getByRole('button', { name: '确认回滚版本', exact: true }).click();
      check(await view.getByRole('tab', { name: '历史', exact: true }).isDisabled(), 'Pending task did not lock modal');
      await view.evaluate(() => { window.__rollback.tasks = window.__rollback.tasks.map(task => task.state === 'queued' ? { ...task, state: 'succeeded' } : task); });
      await view.getByText('最近回滚已核验：', { exact: false }).waitFor();
      reset(); mode = 'early'; await mount(); await select(); await view.getByRole('button', { name: '确认回滚版本', exact: true }).click();
      await view.getByText('最近回滚已核验：', { exact: false }).waitFor();
      check(await view.getByRole('tab', { name: '历史', exact: true }).isEnabled(), 'SSE-before-response left modal permanently busy');
      reset(); mode = 'lost'; await mount(); await select(); await view.getByRole('button', { name: '确认回滚版本', exact: true }).click();
      await view.getByText('回滚结果待核验。', { exact: false }).waitFor();
      check(await view.getByRole('button', { name: '确认回滚版本', exact: true }).count() === 0, 'Unknown rollback allowed replay');
      check(await view.getByRole('tab', { name: '代码与配置', exact: true }).isDisabled(), 'Unknown rollback allowed editor');
      const before = writes.length;
      mode = 'verify'; await view.getByRole('button', { name: '刷新云端部署', exact: true }).click();
      await view.getByText('最近回滚已核验：', { exact: false }).waitFor();
      check(writes.length === before, 'Read-only verification submitted deployment');
      reset(); mode = 'lost'; await mount(); await select(); await view.getByRole('button', { name: '确认回滚版本', exact: true }).click();
      await view.getByRole('button', { name: '接受当前部署，不重试回滚', exact: true }).click();
      await view.getByLabel('输入完整名称确认接受', { exact: true }).fill(name);
      await view.getByRole('button', { name: '确认接受当前部署', exact: true }).click();
      await view.getByRole('button', { name: '回滚至 version-old', exact: true }).waitFor();
      check(record.rollback.status === 'acknowledged', 'Local acceptance did not release lock');
      reset(); mode = 'lost'; await mount(); await select(); await view.getByRole('button', { name: '确认回滚版本', exact: true }).click();
      mode = 'replaced'; await view.getByRole('button', { name: '刷新云端部署', exact: true }).click();
      await view.getByText('同名 Worker 身份已改变', { exact: false }).waitFor();
      check(await view.getByRole('button', { name: '接受当前部署，不重试回滚', exact: true }).count() === 0, 'Replacement could release old identity lock');
      failedRead = true; await view.getByRole('button', { name: '刷新云端部署', exact: true }).click();
      await view.getByText('本次读取未完成，请重试刷新。', { exact: true }).waitFor();
      await view.getByRole('button', { name: '刷新云端部署', exact: true }).click();
      await view.getByText('本次读取未完成，请重试刷新。', { exact: true }).waitFor({ state: 'hidden' });
      check(errors.length === 0, errors.join('\n'));
      outcomes.push({ width, metrics, submissions: writes.length, scenarios: 'secret-confirmation,queued,early-SSE,lost-response,read-only-recovery,local-acceptance,replacement,failed-read-retry' });
    } finally { await context.close(); }
  }
  return outcomes;
}
