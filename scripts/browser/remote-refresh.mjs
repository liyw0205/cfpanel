export default async function remoteRefresh(page, { baseURL = 'http://127.0.0.1:19149', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], sizes = [];
  view.setDefaultTimeout(5000);
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const checkedAt = new Date(Date.now() - 3600000).toISOString(), id = '11111111-2222-4333-8444-555555555555';
  let requests = 0, tasks = [];
  const waitRequests = async expected => {
    for (let i = 0; i < 100; i++) { if (requests === expected) return; await view.waitForTimeout(20); }
    throw new Error(`Automatic requests: ${requests}, expected ${expected}`);
  };
  const cloudflare = { state: 'authorized', certificatePresent: true, checkedAt, stale: false };
  const tunnels = { items: [{ id, name: 'refresh-fixture', ownership: 'remote_only', remoteState: 'connected', connections: 2, localRuntimeState: 'stopped' }], checkedAt, stale: true };
  const emit = () => view.evaluate(data => window.__refreshStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: {} });
  const tick = async milliseconds => view.evaluate(milliseconds => { window.__refreshNow += milliseconds; document.dispatchEvent(new Event('visibilitychange')); }, milliseconds);
  const go = name => view.getByRole('button', { name, exact: true }).click();
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => {
    window.__refreshNow = Date.now(); Date.now = () => window.__refreshNow;
    window.__refreshStreams = [];
    window.EventSource = class extends EventTarget { constructor() { super(); window.__refreshStreams.push(this); } close() {} };
  });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (path === 'tunnels/refresh/automatic') {
      check(request.method() === 'POST', 'Automatic refresh must be authenticated POST');
      requests++;
      const task = { taskId: requests.toString(16).padStart(24, '0'), kind: 'cloudflare.refresh', automatic: true, targetId: 'cloudflare', state: 'queued', phase: 'queued', startedAt: checkedAt, canCancel: true, bytes: 0, total: 0 };
      tasks = [task, ...tasks];
      await send({ task, retryAfterSeconds: 60 }, 202);
      return;
    }
    check(request.method() === 'GET', `Unexpected mutation ${path}`);
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture' });
    if (path === 'status') return send({ version: 'v0.5.2', port: 19119, startedAt: checkedAt });
    if (path === 'config') return send({ cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, binaryMode: 'managed', currentVersion: '2026.12.0', platform: 'linux/amd64' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(tunnels);
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'update/sources') return send({ items: [] });
    throw new Error(`Unexpected API ${path}`);
  });
  try {
    await view.goto(`${baseURL}/overview`);
    await view.getByText('正在刷新远端状态', { exact: true }).waitFor();
    await waitRequests(1);
    await emit();
    for (let i = 0; i < 8; i++) await emit();
    check(requests === 1 && await view.locator('.toast').count() === 0, 'SSE duplicated refresh or generated toast');
    tasks[0] = { ...tasks[0], state: 'succeeded', canCancel: false, result: { count: 1, readOnly: true } };
    tunnels.stale = false; tunnels.checkedAt = new Date().toISOString(); tunnels.items[0].connections = 3;
    await emit();
    check(await view.getByText('正在刷新远端状态', { exact: true }).count() === 0 && (await view.locator('.summary > div').filter({ hasText: '远端连接' }).innerText()).includes('3'), 'Remote success did not update overview');
    await go('Cloudflare 授权');
    check(await view.getByText('已过期', { exact: true }).count() === 0 && await view.getByText('最近验证', { exact: true }).isVisible(), 'Authorization incorrectly expired');
    await go('日志');
    tunnels.stale = true; await emit(); await tick(61000);
    check(requests === 1, 'Log page triggered remote polling');
    await go('隧道管理');
    await view.getByText('正在刷新远端状态', { exact: true }).waitFor();
    await waitRequests(2);
    await emit();
    check(requests === 2, 'Visible tunnel page did not refresh stale cache');
    tasks[0] = { ...tasks[0], state: 'failed', canCancel: false, error: 'context deadline exceeded', result: { readOnly: true } };
    tunnels.error = 'context deadline exceeded'; cloudflare.state = 'unknown'; cloudflare.stale = true;
    await emit();
    await view.getByText('远端状态暂未更新，显示上次结果', { exact: true }).waitFor();
    check(await view.locator('.toast').count() === 0 && requests === 2, 'Automatic failure generated toast or immediate retry');
    await view.evaluate(() => Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' }));
    await tick(61000); await emit();
    check(requests === 2, 'Hidden page refreshed remote state');
    await view.evaluate(() => Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' }));
    tasks.unshift({ ...tasks[0], taskId: 'blocker', kind: 'cloudflare.login', state: 'waiting_user' });
    await emit(); await tick(1000);
    check(requests === 2, 'Authorization task did not block automatic refresh');
    tasks.shift(); await emit();
    await view.getByText('正在刷新远端状态', { exact: true }).waitFor();
    await waitRequests(3);
    await emit(); check(requests === 3, 'Automatic refresh did not resume after task conflict');
    tasks[0] = { ...tasks[0], state: 'succeeded', canCancel: false };
    tunnels.stale = false; delete tunnels.error; cloudflare.state = 'authorized'; cloudflare.stale = false;
    await emit(); await go('日志');
    await view.locator('.task-result summary').first().click();
    check(await view.locator('.task-result pre').first().isVisible(), 'Automatic results are not inspectable in logs');
    for (const width of [320, 390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/remote-refresh-${width}.png`, fullPage: true });
    }
    check(errors.length === 0 && sizes.every(size => size.scroll <= size.width), `Errors/overflow ${JSON.stringify({ errors, sizes })}`);
    return { automaticRequests: requests, singleFlight: true, hiddenAndPageGates: true, conflictGate: true, authorizationStable: true, successUpdates: true, errorsPreserveData: true, automaticSilent: true, JSONInLogs: true, sizes, errors };
  } catch (error) { throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}`); }
  finally { await context.close(); }
}
