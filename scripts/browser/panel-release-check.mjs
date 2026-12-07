export default async function panelReleaseCheck(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], writes = [], sizes = [];
  view.setDefaultTimeout(5000);
  const now = new Date().toISOString(), check = (ok, message) => { if (!ok) throw new Error(message); };
  let reads = 0, mode = 'fresh', held, current = 'v0.12.2', latest = 'v0.12.3';
  const account = { id: 'legacy', name: 'Fixture', state: 'missing', certificatePresent: false, checkedAt: now, stale: false };
  const info = () => ({ current, latest, target: 'linux-arm64', channel: 'stable', available: current !== latest, installable: current !== latest, stale: false, checkedAt: now });
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  await view.clock.install();
  await context.route('https://dash.cloudflare.com/**', route => route.fulfill({ status: 200, contentType: 'text/html', body: '<title>Token fixture</title>' }));
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') { writes.push(path); check(path === 'auth/logout', `Unexpected write ${path}`); return send({}); }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture' });
    if (path === 'status') return send({ version: current, instanceId: 'release-fixture', port: 19119, startedAt: now, dataDir: '/fixture' });
    if (path === 'config') return send({ cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: {}, update: { channel: 'stable', checkIntervalHours: 1 } });
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, binaryMode: 'managed', currentVersion: '2026.12.0', platform: 'linux/arm64' });
    if (path === 'cloudflare/status') return send(account);
    if (path === 'cloudflare/accounts') return send({ items: [account] });
    if (path === 'tunnels') return send({ items: [], checkedAt: now, stale: false });
    if (path === 'tasks') return send({ items: [] });
    if (path === 'panel-update/state') return send({ phase: 'idle' });
    if (path === 'panel-update/sources' || path === 'update/sources') return send({ items: [{ id: 'direct', name: 'GitHub 直连' }] });
    if (path === 'panel-update') {
      reads++;
      if (mode === 'hold') { held = route; return; }
      return mode === 'fail' ? send({ error: { code: 'release_check', message: 'fixture offline' } }, 503) : send(info());
    }
    throw new Error(`Unexpected API ${path}`);
  });
  const navigate = async name => {
    const toggle = view.getByRole('button', { name: '打开导航', exact: true });
    if (await toggle.isVisible()) await toggle.click();
    await view.getByRole('navigation').getByRole('button', { name, exact: true }).click();
  };
  try {
    await view.goto(`${baseURL}/cloudflare`);
    const tokenLink = view.getByRole('link', { name: '获取 Token', exact: true });
    await tokenLink.waitFor();
    check(await tokenLink.getAttribute('href') === 'https://dash.cloudflare.com/profile/api-tokens', 'Token destination');
    check(await tokenLink.getAttribute('rel') === 'noopener noreferrer', 'External link isolation');
    const popupEvent = view.waitForEvent('popup'); await tokenLink.click(); const popup = await popupEvent;
    await popup.waitForLoadState(); check(popup.url() === 'https://dash.cloudflare.com/profile/api-tokens', 'Token popup'); await popup.close();
    await view.getByText('CFPanel v0.12.3 可更新', { exact: true }).waitFor();
    check(reads === 1 && writes.length === 0, 'Initial automatic check or token link submitted a form');
    for (const width of [320, 390, 1440]) {
      await view.setViewportSize({ width, height: 960 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/token-update-${width}.png`, fullPage: true });
    }
    await view.getByRole('button', { name: '前往面板更新', exact: true }).click();
    await view.getByRole('button', { name: '更新 CFPanel', exact: true }).waitFor();
    check(await view.getByText('v0.12.3', { exact: true }).isVisible(), 'Reminder did not open populated update view');
    await view.clock.runFor(1000);
    check(reads === 1, 'Navigation duplicated release checks');
    mode = 'hold'; await view.reload();
    await view.getByText('上次结果', { exact: true }).waitFor();
    check(await view.getByText('v0.12.3', { exact: true }).isVisible(), 'Reload lost cache while rechecking');
    check(await view.getByRole('button', { name: '更新 CFPanel', exact: true }).isDisabled(), 'Cache allowed installation before revalidation');
    check(!!held, 'Automatic revalidation missing');
    await held.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ error: { code: 'release_check', message: 'fixture offline' } }) });
    await view.getByText('暂时无法检查更新，保留上次结果，稍后自动重试。', { exact: true }).waitFor();
    const beforeRetry = reads;
    await view.clock.runFor(10000); check(reads === beforeRetry, 'Failed check retried too quickly');
    mode = 'fresh';
    const retried = view.waitForResponse(response => response.url().endsWith('/api/panel-update'));
    await view.clock.runFor(22000); await retried;
    await view.getByText('上次结果', { exact: true }).waitFor({ state: 'hidden' });
    await navigate('概览');
    const beforeHidden = reads;
    await view.evaluate(() => { Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' }); document.dispatchEvent(new Event('visibilitychange')); });
    await view.clock.fastForward(3600001); check(reads === beforeHidden, 'Hidden page checked updates');
    latest = current;
    const resumed = view.waitForResponse(response => response.url().endsWith('/api/panel-update'));
    await view.evaluate(() => { Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' }); document.dispatchEvent(new Event('visibilitychange')); });
    await resumed; await view.locator('.update-notice').waitFor({ state: 'hidden' });
    await view.getByRole('button', { name: '退出登录', exact: true }).click();
    await view.getByRole('heading', { name: '登录 CFPanel', exact: true }).waitFor();
    const beforeLogout = reads; await view.clock.fastForward(3600001); check(reads === beforeLogout, 'Logged out page checked updates');
    check(sizes.every(size => size.scroll <= size.width), 'Mobile layout overflow');
    check(errors.length === 0 && writes.join(',') === 'auth/logout', `Unexpected errors/writes ${JSON.stringify({ errors, writes })}`);
    return { tokenPopup: true, automaticReminder: true, cachedRecheck: true, retry: true, hiddenAndLogoutStopped: true, reads, sizes, errors };
  } finally { await context.close(); }
}
