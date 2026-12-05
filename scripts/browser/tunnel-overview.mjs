export default async function tunnelOverview(page, { baseURL = 'http://127.0.0.1:19119', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage();
  const checkedAt = new Date().toISOString(), errors = [], writes = [];
  const ids = Array.from({ length: 6 }, (_, index) => `11111111-2222-4333-8444-55555555555${index}`);
  const states = ['running', 'stopped', 'failed', 'backoff', 'unknown', 'stopped'];
  const names = ['alpha', 'beta', 'broken', 'retry', 'remote', 'local-only'];
  const items = ids.map((id, index) => ({ id, name: names[index], originUrl: index === 4 ? '' : 'http://localhost:80', protocol: 'auto', revision: 1, ownership: index === 4 ? 'remote_only' : 'managed', localConfigState: index === 4 ? 'missing_credentials' : 'valid', runtimeMode: index === 4 ? 'none' : 'process', localRuntimeState: states[index], remoteState: index === 5 ? 'unknown' : index === 0 || index === 4 ? 'connected' : 'disconnected', connections: index === 0 ? 2 : index === 4 ? 3 : 0, autoStart: false, credentialsPresent: index !== 4 }));
  let snapshot = { items, checkedAt, stale: false }, tasks = [];
  const cloudflare = { state: 'authorized', certificatePresent: true, checkedAt, stale: false };
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  const rows = () => view.locator('tbody tr td:first-child strong').allTextContents();
  const metric = label => view.locator('.summary > div').filter({ has: view.getByText(label, { exact: true }) }).locator('strong').textContent();
  const emit = () => view.evaluate(data => window.__overviewStreams.filter(stream => stream.url === '/api/events').at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels: snapshot, update: {} });
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => { if (message.type() === 'error') errors.push(message.text()); });
  await view.addInitScript(() => {
    window.__overviewStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) { super(); this.url = url; window.__overviewStreams.push(this); }
      close() {}
    };
  });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = data => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      writes.push(path);
      if (path === 'auth/logout') return send({ ok: true });
      if (path === 'auth/login') return send({ csrf: 'fixture-csrf' });
      throw new Error(`Unexpected write: ${path}`);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.1.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } });
    if (path === 'cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(snapshot);
    if (path === 'tasks' || path === 'update/sources') return send({ items: [] });
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/overview`);
    await view.locator('.summary').getByText('本机运行', { exact: true }).waitFor({ timeout: 3000 });
    check(await metric('本机运行') === '1' && await metric('远端连接') === '5' && await metric('远端隧道') === '5', 'Overview confuses local runtimes, remote connections or merged local-only records');
    const dimensions = [];
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ view: 'overview', width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/overview-${width}.png`, fullPage: true });
    }
    snapshot = { ...snapshot, stale: true, error: 'fixture remote unavailable' };
    await emit();
    await view.getByText('远端统计已过期', { exact: true }).waitFor();
    await view.getByText('fixture remote unavailable', { exact: true }).waitFor();
    check(await metric('远端连接') === '5', 'Stale remote state was replaced by a fabricated zero');
    await view.getByRole('button', { name: '隧道管理', exact: true }).click();
    await view.getByText('远端状态已过期', { exact: true }).waitFor();
    await view.getByText('fixture remote unavailable', { exact: true }).waitFor();
    await view.getByRole('button', { name: '概览', exact: true }).click();
    snapshot = { items: [], checkedAt: '0001-01-01T00:00:00Z', stale: true };
    await emit();
    await view.getByText('尚未读取远端状态', { exact: true }).waitFor();
    check(await metric('远端连接') === '未知' && await metric('远端隧道') === '未知', 'Unchecked remote state was displayed as zero');
    snapshot = { items, checkedAt, stale: false };
    cloudflare.state = 'unverified';
    await emit();
    const overviewCreate = view.getByRole('button', { name: '创建隧道', exact: true });
    check(await overviewCreate.isDisabled(), 'Overview create bypassed Cloudflare authorization');
    cloudflare.state = 'authorized';
    tasks = [{ taskId: '222222222222222222222222', kind: 'cloudflared.install', targetId: 'cloudflared', state: 'running', phase: 'switching', startedAt: checkedAt, canCancel: false, bytes: 0, total: 0 }];
    await emit();
    check(await overviewCreate.isDisabled(), 'Overview create remained enabled during binary maintenance');
    for (const kind of ['tunnel.cleanup', 'tunnel.migrate']) {
      tasks = [{ ...tasks[0], kind, targetId: ids[0] }];
      await emit();
      check(await overviewCreate.isDisabled(), `Overview create bypassed ${kind}`);
      await view.getByRole('button', { name: '隧道管理', exact: true }).click();
      check(await view.getByRole('button', { name: '创建隧道', exact: true }).isDisabled() && await view.getByRole('button', { name: '刷新远端', exact: true }).isDisabled(), `Tunnel list bypassed ${kind}`);
      await view.getByRole('button', { name: '概览', exact: true }).click();
    }
    tasks = [];
    await emit();
    await overviewCreate.click();
    await view.getByRole('dialog', { name: '创建隧道', exact: true }).waitFor();
    check(await view.getByRole('textbox', { name: '源站地址', exact: true }).inputValue() === 'http://localhost:80', 'Overview does not reuse the tunnel default form');
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    const local = view.getByRole('combobox', { name: '本机状态筛选', exact: true });
    const remote = view.getByRole('combobox', { name: '远端状态筛选', exact: true });
    await local.selectOption('running');
    check(JSON.stringify(await rows()) === JSON.stringify(['alpha']), 'Running filter includes non-running or unmanaged tunnels');
    await local.selectOption('stopped');
    check(JSON.stringify(await rows()) === JSON.stringify(['beta', 'local-only']), 'Stopped filter is incorrect');
    await local.selectOption('failed');
    check(JSON.stringify(await rows()) === JSON.stringify(['broken']), 'Failed filter is incorrect');
    await local.selectOption('backoff');
    check(JSON.stringify(await rows()) === JSON.stringify(['retry']), 'Backoff filter is incorrect');
    await local.selectOption('unmanaged');
    check(JSON.stringify(await rows()) === JSON.stringify(['remote']), 'Unmanaged filter is incorrect');
    await local.selectOption('all');
    await remote.selectOption('connected');
    await view.getByRole('textbox', { name: '搜索隧道', exact: true }).fill('alpha');
    check(JSON.stringify(await rows()) === JSON.stringify(['alpha']), 'Search and remote filter do not combine');
    await view.getByRole('button', { name: 'Cloudflare 授权', exact: true }).click();
    await view.getByRole('button', { name: '隧道管理', exact: true }).click();
    check(await view.getByRole('textbox', { name: '搜索隧道', exact: true }).inputValue() === 'alpha' && await remote.inputValue() === 'connected', 'Page navigation discarded search/filter state');
    await local.selectOption('running');
    await view.getByRole('button', { name: '概览', exact: true }).click();
    await overviewCreate.click();
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    check(await local.inputValue() === 'running' && await remote.inputValue() === 'connected' && await view.getByRole('textbox', { name: '搜索隧道', exact: true }).inputValue() === 'alpha', 'Overview create discarded existing filters');
    await emit();
    check(JSON.stringify(await rows()) === JSON.stringify(['alpha']), 'SSE update changed the combined filters');
    await local.selectOption('all');
    await view.getByRole('textbox', { name: '搜索隧道', exact: true }).fill('not-found');
    await view.getByText('无匹配隧道', { exact: true }).waitFor();
    await view.getByRole('textbox', { name: '搜索隧道', exact: true }).fill('');
    await remote.selectOption('all');
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ view: 'tunnels', width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/filters-${width}.png`, fullPage: true });
    }
    await local.selectOption('running');
    await view.getByRole('button', { name: '退出登录', exact: true }).click();
    await view.getByRole('textbox', { name: 'Token', exact: true }).fill('fixture-token');
    await view.getByRole('button', { name: '登录', exact: true }).click();
    await local.waitFor();
    check(await local.inputValue() === 'all' && await remote.inputValue() === 'all' && await view.getByRole('textbox', { name: '搜索隧道', exact: true }).inputValue() === '', 'Logout retained previous search/filter state');
    check(writes.join(',') === 'auth/logout,auth/login' && dimensions.every(size => size.scroll <= size.width) && errors.length === 0, `Unexpected writes/overflow/errors: ${JSON.stringify({ writes, dimensions, errors })}`);
    return { separateRuntimeAndRemoteStats: true, localOnlyNotRemote: true, staleMarked: true, staleErrorVisible: true, uncheckedUnknown: true, overviewCreateReused: true, createGated: true, cliTasksGated: true, combinedFilters: true, navigationRetained: true, sseRetained: true, logoutCleared: true, dimensions, errors };
  } catch (error) {
    throw new Error(`${error.message}\nErrors: ${JSON.stringify(errors)}\nPage: ${await view.locator('body').innerText()}`);
  } finally { await context.close(); }
}
