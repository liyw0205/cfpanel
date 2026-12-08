export default async function workerDelete(page, { baseURL = 'http://127.0.0.1:25437', screenshotDir } = {}) {
  const outcomes = [];
  for (const width of [1280, 390]) {
    const context = await page.context().browser().newContext({ viewport: { width, height: 900 }, acceptDownloads: true });
    const view = await context.newPage(), errors = [], mutations = [], reads = [];
    view.setDefaultTimeout(8000); view.on('pageerror', error => errors.push(error.message));
    const name = 'cleanup-worker', now = new Date().toISOString(), snapshotID = '1'.repeat(24), identity = 'a'.repeat(32);
    const domain = { id: 'd'.repeat(32), hostname: 'app.example.com', service: name, environment: 'production', zone_id: 'c'.repeat(32), zone_name: 'example.com', fingerprint: 'd'.repeat(64) };
    const routeItem = { id: 'e'.repeat(32), pattern: 'example.com/api/*', script: name, fingerprint: 'e'.repeat(64), editable: true };
    let record = { profileId: 'legacy', accountId: identity, provider: 'workers', name, ownership: 'adopted', status: 'ready', revision: 1, fingerprint: 'f'.repeat(64) };
    let visible = true, domains = [domain], routes = [routeItem], cleanup = true, mode = '', sequence = 0;
    const preview = () => ({ name, tag: mode === 'replaced' ? 'c'.repeat(32) : 'b'.repeat(32), etag: 'etag', fingerprint: 'f'.repeat(64), identityFingerprint: mode === 'replaced' ? 'c'.repeat(64) : 'f'.repeat(64), hasAssets: true, domains, routes, detachRoutes: cleanup ? routes.map(item => ({ ...item, zoneId: 'c'.repeat(32) })) : [], cleanup, namespaces: [], preserved: [{ name: 'DATA', type: 'kv_namespace', id: '9'.repeat(32) }], blockers: cleanup ? [] : ['请先解除当前 Worker 的域名和路由'] });
    const entry = { id: snapshotID, purpose: 'delete', name, accountId: identity, createdAt: now, versionId: '', deploymentId: '', moduleCount: 1, bundleSha256: 'f'.repeat(64) };
    const check = (ok, message) => { if (!ok) throw Error(message); };
    await view.route('**/api/**', async route => {
      const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
      const send = (body, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
      if (request.method() === 'GET') {
        reads.push(path);
        if (path.endsWith('/download')) return route.fulfill({ contentType: 'application/zip', body: 'ZIP fixture' });
        if (path.endsWith('/worker-history')) return send({ items: [{ name, count: 1, latest: entry }] });
        if (path.endsWith('/history')) return send({ items: [entry], limit: 10 });
        if (path.endsWith(`/history/${snapshotID}`)) return send({ schema: 2, id: snapshotID, entry, name, accountId: identity, scriptType: 'service_worker', bundle: { mainModule: 'worker.js', modules: [{ name: 'worker.js', type: 'esm', content: 'ZXhwb3J0IGRlZmF1bHQge30=' }] }, settings: { bindings: [{ name: 'SECRET', type: 'secret_text' }] }, deletion: preview() });
        if (path.endsWith('/deletion')) return send({ preview: visible ? preview() : undefined, record, outcome: visible ? mode === 'replaced' ? 'replaced' : 'present' : 'absent', checkedAt: now, cacheMiss: false, stale: false });
        if (path.endsWith(`/workers/${name}`)) {
          check(visible, 'Deleted Worker was fetched again');
          return send({ worker: { name, tag: 'b'.repeat(32), etag: 'etag', fingerprint: 'f'.repeat(64), hasModules: true, bindings: [] }, record, checkedAt: now, stale: false, cacheMiss: false });
        }
        if (path === 'apps/accounts') return send({ items: [{ id: 'legacy', name: '测试账号', accountId: identity, configured: false, tokens: {} }], global: { configured: false } });
        throw Error(`Unexpected GET ${path}`);
      }
      const body = request.postDataJSON(), action = path.split('/').at(-1);
      let state = 'succeeded', result = {}, kind = `apps.worker.deletion.${action}`;
      if (action === 'refresh') {
        if (path.includes('/deletion/')) { cleanup = record?.deleteIntent?.plan?.detach ?? body.detachAssociations; if (mode === 'failed') state = 'failed'; }
        else kind = 'apps.worker.refresh';
      } else if (action === 'delete') {
        check(body.confirmName === name && body.revision === record.revision && body.detachAssociations === true, 'Deletion confirmation/scope wrong');
        mutations.push('delete'); domains = [];
        record = { ...record, revision: record.revision + 1, deleteIntent: { taskId: snapshotID, fingerprint: 'f'.repeat(64), plan: { detach: true, snapshotId: snapshotID, identityFingerprint: 'f'.repeat(64), stage: 'ready', steps: [{ kind: 'domain', id: domain.id, zoneId: domain.zone_id, name: domain.hostname, state: 'verified' }, { kind: 'route', id: routeItem.id, zoneId: domain.zone_id, name: routeItem.pattern, state: 'ready' }] } } };
        state = mode === 'queued' ? 'queued' : 'partial'; result = { verifyRequired: true, snapshotId: snapshotID };
      } else if (action === 'continue') {
        check(body.confirmName === name && record.deleteIntent.plan.stage === 'ready' && !record.deleteIntent.plan.steps.some(step => step.state === 'submitted'), 'Unsafe continuation');
        mutations.push('continue'); visible = false; record = undefined; routes = [];
        result = { deleted: true, verified: true, snapshotId: snapshotID };
      } else if (action === 'acknowledge') {
        check(body.confirmName === name, 'Acceptance missing name'); delete record.deleteIntent; record.revision++; result = { accepted: true };
      } else throw Error(`Unexpected mutation ${path}`);
      const task = { taskId: String(++sequence).padStart(24, '0'), kind, state, targetId: 'account:legacy', startedAt: now, finishedAt: now, result };
      return send(task, 202);
    });
    await view.route(`${baseURL}/`, route => route.fulfill({ contentType: 'text/html', body: '<!doctype html><html><head><link rel="stylesheet" href="/src/style.css"></head><body><div id="app"></div></body></html>' }));
    const mountDetails = async () => view.evaluate(async name => {
      document.getElementById('app').__vue_app__?.unmount();
      const { createApp, h, reactive } = await import('/node_modules/.vite/deps/vue.js');
      const { default: Pane } = await import('/src/components/WorkerDetailsDialog.vue');
      const state = reactive({ tasks: [], closed: false }); window.__workerDeletion = state;
      createApp({ render: () => h(Pane, { accountId: 'legacy', workerName: name, tasks: state.tasks, onChanged: task => { if (task) state.tasks = [task, ...state.tasks]; }, onClose: () => { state.closed = true; } }) }).mount('#app');
    }, name);
    try {
      await view.goto(`${baseURL}/`); await mountDetails();
      await view.getByRole('tab', { name: '删除', exact: true }).click();
      const toggle = view.getByRole('checkbox', { name: '解除此 Worker 的自定义域名和路由' });
      check(await toggle.isChecked(), 'Cleanup not enabled by default');
      await view.getByRole('button', { name: '确认删除远端 Worker', exact: true }).waitFor();
      await toggle.uncheck(); await view.getByRole('button', { name: '确认删除远端 Worker', exact: true }).waitFor({ state: 'hidden' });
      await toggle.check(); await view.getByLabel('输入完整名称确认删除').fill('wrong');
      check(await view.getByRole('button', { name: '确认删除远端 Worker', exact: true }).isDisabled(), 'Wrong name allowed deletion');
      await view.getByLabel('输入完整名称确认删除').fill(name); mode = 'queued';
      await view.getByRole('button', { name: '确认删除远端 Worker', exact: true }).click();
      check(await view.getByRole('tab', { name: '历史', exact: true }).isDisabled(), 'Queued operation did not lock dialog');
      await view.evaluate(() => { window.__workerDeletion.tasks = window.__workerDeletion.tasks.map(task => task.state === 'queued' ? { ...task, state: 'partial' } : task); }); mode = '';
      await view.getByText('删除流程尚未完成。', { exact: false }).waitFor();
      check(await view.getByRole('button', { name: '确认删除远端 Worker', exact: true }).count() === 0, 'Pending deletion can replay');
      await view.getByRole('button', { name: '刷新删除预览与远端状态', exact: true }).click();
      await view.getByRole('button', { name: '继续剩余删除步骤', exact: true }).waitFor();
      const metrics = await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialog: document.querySelector('dialog').getBoundingClientRect().width }));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v034-worker-delete-pending-${width}.png` });
      check(mutations.join(',') === 'delete', 'Refresh repeated deletion');
      await view.getByLabel('输入完整名称确认接受').fill(name);
      await view.getByRole('button', { name: '继续剩余删除步骤', exact: true }).click();
      await view.getByText('Worker 已删除，数据资源保留。删除前快照仍可在历史中查看和下载。', { exact: true }).waitFor();
      check(await view.getByRole('tab', { name: '域名', exact: true }).isDisabled(), 'Deleted Worker still editable');
      check(!await view.evaluate(() => window.__workerDeletion.closed), 'Deletion closed snapshot access');
      const download = view.waitForEvent('download'); await view.getByRole('button', { name: '下载删除前快照', exact: true }).click(); await download;
      await view.getByRole('tab', { name: '历史', exact: true }).click();
      await view.getByRole('button', { name: '查看 删除前 快照', exact: true }).click();
      await view.getByText('Service Worker', { exact: true }).first().waitFor();
      check(await view.getByRole('button', { name: '载入历史代码草稿', exact: true }).isDisabled(), 'Service Worker snapshot converted to Module draft');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/v034-worker-delete-history-${width}.png` });
      await view.evaluate(async () => {
        document.getElementById('app').__vue_app__?.unmount();
        const { createApp, h } = await import('/node_modules/.vite/deps/vue.js');
        const { default: Pane } = await import('/src/components/ApplicationsView.vue');
        createApp({ render: () => h(Pane, { tasks: [] }) }).mount('#app');
      });
      await view.getByRole('button', { name: 'Worker 历史快照', exact: true }).click();
      await view.getByLabel('历史 Worker', { exact: true }).waitFor();
      await view.getByRole('button', { name: '查看 删除前 快照', exact: true }).waitFor();
      check(reads.some(path => path.endsWith('/worker-history')), 'Deleted history not discoverable without Token');
      visible = true; routes = [routeItem]; record = { profileId: 'legacy', accountId: identity, provider: 'workers', name, status: 'ready', revision: 10, deleteIntent: { taskId: snapshotID, fingerprint: 'f'.repeat(64), plan: { detach: true, snapshotId: snapshotID, identityFingerprint: 'f'.repeat(64), stage: 'ready', steps: [{ kind: 'route', id: routeItem.id, zoneId: domain.zone_id, name: routeItem.pattern, state: 'submitted' }] } } };
      await mountDetails(); await view.getByText('删除流程尚未完成。', { exact: false }).waitFor();
      check(await view.getByRole('button', { name: '继续剩余删除步骤', exact: true }).count() === 0, 'Unknown submitted step can replay');
      mode = 'replaced'; await view.getByRole('button', { name: '刷新删除预览与远端状态', exact: true }).click();
      await view.getByText('远端出现了不同身份的同名 Worker，不会继续删除。', { exact: false }).waitFor();
      check(await view.getByRole('button', { name: '继续剩余删除步骤', exact: true }).count() === 0, 'Replacement can be deleted');
      await view.getByLabel('输入完整名称确认接受').fill(name);
      await view.getByRole('button', { name: '接受当前状态，不重试删除', exact: true }).click();
      check(mutations.join(',') === 'delete,continue', 'Acceptance replayed deletion');
      mode = 'failed'; await view.getByRole('button', { name: '刷新删除预览与远端状态', exact: true }).click();
      await view.getByText('本次核对未完成，请重试刷新；详情见日志。', { exact: true }).waitFor();
      check(await view.locator('.error-notice').count() === 0, 'Permanent error banner introduced');
      check(metrics.scroll <= width && metrics.dialog <= width && errors.length === 0, 'Layout/runtime error');
      outcomes.push({ width, metrics, mutations, errors });
    } finally { await context.close(); }
  }
  return outcomes;
}
