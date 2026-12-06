export default async function operationLogs(page, { baseURL = 'http://127.0.0.1:19149', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], writes = [], sizes = [];
  view.setDefaultTimeout(5000);
  const startedAt = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555';
  let sequence = 0, mode = 'queued', taskReads = 0;
  const makeTask = (kind, state, extra = {}) => ({ taskId: (++sequence).toString(16).padStart(24, '0'), kind, state, targetId: kind.startsWith('tunnel.') ? id : 'cloudflare', phase: state === 'waiting_user' ? 'waiting_user' : 'reading_remote_tunnels', startedAt, canCancel: ['queued', 'running', 'waiting_user'].includes(state), bytes: 0, total: 0, ...extra });
  let tasks = [makeTask('cloudflare.refresh', 'succeeded', { result: { items: [{ marker: 'LOG_ONLY_RESULT' }] } }), makeTask('cloudflare.import', 'failed', { error: 'context deadline exceeded' }), makeTask('cloudflared.install', 'succeeded', { result: { installed: true } }), makeTask('backup.create', 'succeeded', { result: { saved: true } })];
  const cloudflare = { state: 'authorized', certificatePresent: true, checkedAt: startedAt, stale: false };
  const tunnels = { items: [{ id, name: 'logs-fixture', ownership: 'managed', revision: 1, originUrl: 'http://localhost:80', protocol: 'auto', localConfigState: 'valid', localRuntimeState: 'stopped', runtimeMode: 'process', remoteState: 'disconnected', connections: 0, autoStart: false, credentialsPresent: true }], checkedAt: startedAt, stale: false };
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const emit = () => view.evaluate(data => window.__operationStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: {} });
  const dismiss = async () => { const close = view.getByRole('button', { name: '关闭提示', exact: true }); if (await close.count()) await close.click(); };
  const go = async name => view.getByRole('button', { name, exact: true }).click();
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => {
    window.__operationStreams = [];
    window.EventSource = class extends EventTarget { constructor(url) { super(); this.url = url; window.__operationStreams.push(this); } close() {} };
  });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      writes.push(path);
      if (/^tasks\/[^/]+\/cancel$/.test(path)) {
        tasks = tasks.map(task => task.taskId === path.split('/')[1] ? { ...task, state: 'cancelled', canCancel: false, finishedAt: startedAt } : task);
        return send({ ok: true });
      }
      check(['tunnels/refresh', 'cloudflare/login'].includes(path), `Unexpected write: ${path}`);
      const kind = path === 'cloudflare/login' ? 'cloudflare.login' : 'cloudflare.refresh';
      const task = makeTask(kind, kind === 'cloudflare.login' ? 'waiting_user' : mode === 'fast' ? 'succeeded' : 'queued', kind === 'cloudflare.login' ? { url: 'https://dash.cloudflare.com/fixture-auth' } : {});
      tasks = [task, ...tasks];
      if (['race', 'observed-race'].includes(mode) && kind === 'cloudflare.refresh') {
        if (mode === 'observed-race') await emit();
        tasks = [{ ...task, state: 'succeeded', canCancel: false, finishedAt: startedAt }, ...tasks.slice(1)];
        await emit();
      }
      return send(task, 202);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.5.1', port: 19119, dataDir: '/fixture', startedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, platform: 'linux/amd64', currentVersion: '2026.12.0', binaryMode: 'managed' });
    if (path === 'tasks') { taskReads++; return send({ items: tasks }); }
    if (path === 'update/sources') return send({ items: [] });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(tunnels);
    if (path === 'backups') return send({ items: [], limit: 5 });
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/overview`);
    await view.getByRole('button', { name: '查看日志', exact: true }).waitFor();
    check(await view.locator('.toast, .task-row').count() === 0, 'History notified or overview still contains tasks');
    for (const name of ['隧道管理', 'Cloudflare 授权', 'cloudflared', '备份管理']) {
      await go(name);
      check(await view.locator('.task-row, .task-result').count() === 0, `${name} still contains tasks or JSON`);
    }
    await go('日志');
    check(await view.locator('.task-row').count() === 4, 'All logs missing history');
    for (const [name, label] of [[/^隧道/, '刷新隧道'], [/^授权/, '导入授权证书'], [/^cloudflared/, 'cloudflared 安装 / 更新'], [/^备份/, '创建配置备份']]) {
      await view.getByRole('tab', { name }).click();
      check(await view.locator('.task-row').count() === 1 && await view.getByText(label, { exact: true }).isVisible(), 'Incorrect category');
    }
    await view.getByRole('tab', { name: /^全部/ }).click();
    await view.getByRole('combobox', { name: '日志状态筛选', exact: true }).selectOption('attention');
    check(await view.locator('.task-row').count() === 1, 'Attention filter failed');
    await view.getByRole('combobox', { name: '日志状态筛选', exact: true }).selectOption('all');
    await view.getByRole('textbox', { name: '搜索操作日志', exact: true }).fill('备份');
    check(await view.locator('.task-row').count() === 1, 'Search failed');
    await view.getByRole('textbox', { name: '搜索操作日志', exact: true }).fill('');
    await view.getByRole('tab', { name: /^全部/ }).focus(); await view.keyboard.press('ArrowRight');
    check(await view.getByRole('tab', { name: /^隧道/ }).getAttribute('aria-selected') === 'true', 'Keyboard tabs failed');
    check(!(await view.locator('body').innerText()).includes('LOG_ONLY_RESULT'), 'JSON is not collapsed by default');
    await view.locator('.task-result summary').click();
    check(await view.locator('.task-result pre').isVisible() && (await view.locator('.task-result pre').innerText()).includes('LOG_ONLY_RESULT'), 'Log result JSON unavailable');
    await go('隧道管理'); await go('刷新远端');
    await view.getByRole('status').getByText('刷新隧道已提交', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '刷新远端', exact: true }).isDisabled(), 'Queued refresh is not gated');
    tasks = [{ ...tasks[0], state: 'succeeded', canCancel: false, finishedAt: startedAt }, ...tasks.slice(1)]; await emit();
    await view.getByRole('status').getByText('刷新成功', { exact: true }).waitFor();
    await dismiss(); await emit();
    const reads = taskReads, response = view.waitForResponse(response => response.url().endsWith('/api/tasks'));
    await view.evaluate(() => document.dispatchEvent(new Event('visibilitychange'))); await response;
    check(taskReads > reads && await view.locator('.toast').count() === 0, 'Repeated SSE/HTTP notified again');
    for (const nextMode of ['fast', 'race', 'observed-race']) {
      mode = nextMode; await go('刷新远端');
      await view.getByRole('status').getByText('刷新成功', { exact: true }).waitFor();
      await dismiss(); await emit(); check(await view.locator('.toast').count() === 0, `${nextMode} duplicate notification`);
    }
    mode = 'queued';
    for (const [state, expected] of [['failed', '刷新隧道失败'], ['partial', '刷新隧道部分完成'], ['interrupted', '刷新隧道已中断']]) {
      await go('刷新远端');
      tasks = [{ ...tasks[0], state, canCancel: false, finishedAt: startedAt, error: 'context deadline exceeded' }, ...tasks.slice(1)]; await emit();
      await view.getByRole('alert').getByText(new RegExp(expected)).waitFor();
      check(await view.getByRole('status').getByText('刷新成功', { exact: true }).count() === 0, `${state} was reported as success`); await dismiss();
    }
    await go('刷新远端');
    tasks = [{ ...tasks[0], state: 'succeeded', canCancel: false, result: { dnsError: 'DNS query timed out or could not reach Cloudflare' } }, ...tasks.slice(1)]; await emit();
    await view.getByRole('alert').getByText(/域名同步失败/).waitFor(); await dismiss();
    await go('Cloudflare 授权'); await go('重新授权');
    await view.getByRole('link', { name: '打开 Cloudflare', exact: true }).waitFor();
    check(await view.locator('.task-row').count() === 0, 'Login reintroduced its task list');
    await go('日志'); await view.getByRole('tab', { name: /^授权/ }).click();
    await view.getByRole('button', { name: '取消任务', exact: true }).click();
    await view.getByRole('status').getByText('Cloudflare 授权已取消', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '取消任务', exact: true }).count() === 0, 'Cancelled task remains cancellable'); await dismiss();
    await view.getByRole('tab', { name: /^全部/ }).click();
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/operation-logs-${width}.png`, fullPage: true });
    }
    check(errors.length === 0 && sizes.every(size => size.scroll <= size.width), `Browser errors/overflow: ${JSON.stringify({ errors, sizes })}`);
    return { categorizedLogs: true, businessListsRemoved: true, collapsedLogJSON: true, filtersAndKeyboard: true, historySilent: true, SSEHTTPDeduplicated: true, fastAndEventRace: true, failureStates: true, DNSWarning: true, authorizationLinkPreserved: true, cancelAndPoll: true, writes, taskReads, sizes, errors };
  } catch (error) { throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}`); }
  finally { await context.close(); }
}
