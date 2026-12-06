export default async function tunnelLogs(page, { baseURL = 'http://127.0.0.1:19119', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage();
  const ids = ['11111111-2222-4333-8444-555555555555', 'aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee'];
  const items = ids.map((id, index) => ({ id, name: `logs-${index + 1}`, originUrl: 'http://localhost:8080', protocol: 'auto', revision: 1, ownership: 'managed', localConfigState: 'valid', runtimeMode: 'process', localRuntimeState: 'running', remoteState: 'connected', connections: 1, autoStart: false, credentialsPresent: true }));
  const snapshot = { items, checkedAt: new Date().toISOString(), stale: false };
  const cloudflare = { state: 'authorized', certificatePresent: true, checkedAt: snapshot.checkedAt, stale: false };
  const errors = [], writes = [];
  let holdNext = false, held;
  const frames = () => view.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  const shown = () => view.locator('.tunnel-log pre').textContent();
  async function open(index) {
    await view.getByRole('button', { name: '查看隧道', exact: true }).nth(index).click();
    await view.getByRole('dialog').getByRole('button', { name: '日志', exact: true }).click();
  }
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => { if (message.type() === 'error') errors.push(message.text()); });
  await view.addInitScript(({ snapshot, cloudflare }) => {
    window.__logStreams = [];
    window.__copiedLogs = '';
    window.__denyCopy = false;
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async text => {
      if (window.__denyCopy) throw new Error('clipboard denied');
      window.__copiedLogs = text;
    } } });
    const exec = document.execCommand.bind(document);
    document.execCommand = (...args) => window.__denyCopy ? false : exec(...args);
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super(); this.url = url; this.closed = false; window.__logStreams.push(this);
        if (url === '/api/events') setTimeout(() => this.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify({ tasks: [], cloudflare, tunnels: snapshot, update: {} }) })), 0);
      }
      close() { this.closed = true; }
    };
  }, { snapshot, cloudflare });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = data => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') { writes.push(path); return send({}); }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.1.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: snapshot.checkedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } });
    if (path === 'cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(snapshot);
    if (path === 'tasks' || path === 'update/sources') return send({ items: [] });
    if (/^tunnels\/[^/]+\/logs$/.test(path)) {
      if (holdNext) { holdNext = false; held(route); return; }
      return send({ lines: [`${path.split('/')[1]}: current log`] });
    }
    throw new Error(`Unexpected fixture API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/tunnels`);
    await open(0);
    await view.getByText(`${ids[0]}: current log`, { exact: true }).waitFor();
    holdNext = true;
    const delayed = new Promise(resolve => { held = resolve; });
    await view.getByRole('button', { name: '刷新日志', exact: true }).click();
    const oldRoute = await delayed;
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    await open(1);
    await view.getByText(`${ids[1]}: current log`, { exact: true }).waitFor();
    await oldRoute.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ lines: ['old tunnel response'] }) });
    await frames();
    check(await shown() === `${ids[1]}: current log`, `A delayed log response replaced tunnel B logs: ${await shown()}`);
    const copy = view.getByRole('button', { name: '复制日志', exact: true });
    const clear = view.getByRole('button', { name: '清空显示', exact: true });
    await copy.click();
    check(await view.evaluate(() => window.__copiedLogs) === await shown(), 'Copied logs differ from displayed logs');
    await view.getByRole('button', { name: '跟随日志', exact: true }).click();
    const emit = (event, lines) => view.evaluate(({ event, lines }) => {
      const stream = window.__logStreams.at(-1);
      stream.dispatchEvent(new MessageEvent(event, { data: JSON.stringify({ lines }) }));
    }, { event, lines });
    await emit('snapshot', ['INF Starting tunnel', 'INF Registered connection']);
    await clear.click();
    check(await shown() === '暂无日志' && await copy.isDisabled() && await clear.isDisabled(), 'Clearing must empty the display and disable empty actions');
    check(await view.getByRole('button', { name: '暂停跟随', exact: true }).isVisible(), 'Clearing unexpectedly stopped following');
    await emit('append', ['INF New connection']);
    await copy.click();
    check(await view.evaluate(() => window.__copiedLogs) === 'INF New connection', 'Cleared history leaked into the next copy');
    await view.evaluate(() => { window.__denyCopy = true; });
    await copy.click();
    await view.getByText('复制日志失败', { exact: true }).waitFor();
    await view.evaluate(() => { window.__denyCopy = false; });
    await view.getByRole('button', { name: '暂停跟随', exact: true }).click();
    holdNext = true;
    const pendingClear = new Promise(resolve => { held = resolve; });
    await view.getByRole('button', { name: '刷新日志', exact: true }).click();
    const clearRoute = await pendingClear;
    await clear.click();
    await clearRoute.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ lines: ['before clear'] }) });
    await frames();
    check(await shown() === '暂无日志', 'A pending refresh undid the clear action');
    await view.getByRole('button', { name: '刷新日志', exact: true }).click();
    await view.getByText(`${ids[1]}: current log`, { exact: true }).waitFor();
    const dimensions = [];
    for (const width of [320, 390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialogScroll: document.querySelector('dialog').scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/logs-${width}.png`, fullPage: true });
    }
    check(dimensions.every(size => size.scroll <= size.width && size.dialogScroll <= size.dialogWidth), 'Log toolbar overflows its viewport or dialog');
    check(writes.length === 0 && errors.length === 0, `Unexpected writes/errors: ${JSON.stringify({ writes, errors })}`);
    return { lateResponseIsolated: true, copiedDisplayedLogs: true, clearOnlyDisplay: true, followAfterClear: true, clipboardFailureVisible: true, pendingRefreshDiscarded: true, dimensions, writes, errors };
  } finally {
    await context.close();
  }
}
