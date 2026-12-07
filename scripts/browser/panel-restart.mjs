export default async function panelRestart(page, { baseURL = 'http://127.0.0.1:19149', scenario = 'success', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], sizes = [];
  view.setDefaultTimeout(5000);
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const now = new Date().toISOString(), updateID = '111111111111111111111111';
  let state = { phase: 'idle' }, currentVersion = 'v0.5.2', ready = true, offline = false, stateReads = 0, readyReads = 0, installs = 0, navigations = 0;
  const sources = [{ id: 'direct', name: 'GitHub 直连' }, { id: 'ghfast', name: 'ghfast.top' }, { id: 'gh-proxy', name: 'gh-proxy.com' }];
  view.on('pageerror', error => errors.push(error.message));
  view.on('request', request => { if (request.isNavigationRequest() && request.frame() === view.mainFrame()) navigations++; });
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  await view.clock.install({ time: new Date(now) });
  await view.route('**/readyz', route => { readyReads++; return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ready }) }); });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      check(path === 'panel-update/install' && request.postDataJSON().source === 'ghfast', `Unexpected mutation/source: ${path}`);
      installs++;
      state = { id: updateID, phase: 'downloading', version: 'v0.5.3', bytes: 1048576, total: 4194304, startedAt: now, changedAt: now };
      return send(state, 202);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture' });
    if (path === 'status') return send({ version: currentVersion, port: 19119, dataDir: '/fixture', startedAt: now });
    if (path === 'config') return send({ cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: {}, update: { channel: 'stable' } });
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, binaryMode: 'managed', currentVersion: '2026.12.0', platform: 'linux/arm64' });
    if (path === 'cloudflare/status') return send({ state: 'missing', certificatePresent: false, checkedAt: now, stale: true });
    if (path === 'cloudflare/accounts') return send({ items: [] });
    if (path === 'tasks') return send({ items: [] });
    if (path === 'tunnels') return send({ items: [], checkedAt: now, stale: true });
    if (path === 'update/sources' || path === 'panel-update/sources') return send({ items: sources });
    if (path === 'panel-update') return send({ current: currentVersion, latest: 'v0.5.3', target: 'linux-arm64', available: true, installable: true, stale: false, checkedAt: now });
    if (path === 'panel-update/state') {
      stateReads++;
      return offline ? send({ error: { code: 'unavailable', message: 'restarting fixture' } }, 503) : send(state);
    }
    throw new Error(`Unexpected API ${path}`);
  });
  const refresh = async () => {
    const response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/state'));
    await view.evaluate(() => document.dispatchEvent(new Event('visibilitychange'))); await response;
  };
  const sourceChoice = () => view.locator('.download-choices button').last();
  try {
    await view.goto(`${baseURL}/panel-update`);
    await view.getByText('空闲', { exact: true }).waitFor();
    await sourceChoice().click();
    await view.getByRole('dialog').getByRole('button', { name: 'ghfast.top', exact: true }).click();
    await view.reload(); await sourceChoice().getByText('ghfast.top', { exact: true }).waitFor();
    await view.getByRole('button', { name: 'cloudflared', exact: true }).click();
    await sourceChoice().click();
    await view.getByRole('dialog').getByRole('button', { name: 'gh-proxy.com', exact: true }).click();
    await view.getByRole('button', { name: '面板更新', exact: true }).click();
    await sourceChoice().getByText('ghfast.top', { exact: true }).waitFor();
    await view.getByRole('button', { name: '检查更新', exact: true }).click();
    await view.getByRole('button', { name: '更新 CFPanel', exact: true }).click();
    await view.getByRole('checkbox').check(); await view.getByRole('button', { name: '确认更新', exact: true }).click();
    const progress = view.getByRole('progressbar', { name: 'CFPanel 下载进度', exact: true });
    await view.getByText(/25%/).waitFor();
    check(await progress.getAttribute('value') === '1048576' && await progress.getAttribute('max') === '4194304', 'Download progress is not based on bytes');
    state.bytes = 2097152; await refresh(); await view.getByText(/50%/).waitFor();
    for (const width of [320, 390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/panel-progress-${scenario}-${width}.png`, fullPage: true });
    }
    state.phase = 'restarting'; state.bytes = state.total;
    await refresh(); await view.getByText('正在连接更新后的面板', { exact: true }).waitFor();
    const before = navigations;
    await view.clock.runFor(1000);
    check(navigations === before && readyReads === 0, 'Old ready backend triggered a premature refresh');
    if (scenario === 'leave') {
      await view.getByRole('button', { name: '概览', exact: true }).click();
      await view.waitForTimeout(30);
      const reads = stateReads; state.phase = 'succeeded'; currentVersion = 'v0.5.3';
      await view.clock.runFor(15000);
      check(stateReads === reads && navigations === before, 'Unmounted updater kept polling or reloaded');
    } else if (scenario === 'failure') {
      state.phase = 'rolled_back'; state.error = 'fixture rollback';
      await view.clock.runFor(500);
      await view.getByRole('status').getByText('CFPanel 已回滚至旧版本', { exact: true }).waitFor();
      await view.clock.runFor(12000);
      check(navigations === before && await view.getByText(/重启连接超时/).count() === 0, 'Confirmed rollback reloaded or became a timeout');
    } else {
      if (scenario === 'timeout') {
        offline = true; await view.clock.runFor(10000);
        await view.getByRole('button', { name: '重试连接', exact: true }).waitFor();
        check(await view.getByRole('alert').getByText(/重启连接超时（10 秒）/).count() > 0 && navigations === before, 'Restart timeout was not shown');
        const reads = stateReads;
        offline = false; state.phase = 'succeeded'; currentVersion = 'v0.5.3';
        await view.clock.runFor(5000);
        check(stateReads === reads && navigations === before, 'Timed-out updater silently resumed');
        const navigation = view.waitForEvent('framenavigated', frame => frame === view.mainFrame());
        await view.getByRole('button', { name: '重试连接', exact: true }).click(); await navigation;
      } else {
        state.phase = 'succeeded';
        let response = view.waitForResponse(response => response.url().endsWith('/readyz'));
        await view.clock.runFor(500); await response; await view.waitForTimeout(20);
        check(navigations === before, 'Old version passed the restart check');
        currentVersion = 'v0.5.3'; ready = false;
        response = view.waitForResponse(response => response.url().endsWith('/readyz'));
        await view.clock.runFor(500); await response; await view.waitForTimeout(20);
        check(navigations === before, 'Unready new backend passed the restart check');
        ready = true;
        const navigation = view.waitForEvent('framenavigated', frame => frame === view.mainFrame());
        await view.clock.runFor(500); await navigation;
      }
      await sourceChoice().getByText('ghfast.top', { exact: true }).waitFor();
      await view.getByText('空闲', { exact: true }).waitFor();
      await view.clock.runFor(12000);
      check(navigations === before + 1 && installs === 1, 'Successful update reloaded repeatedly or resubmitted install');
      const saved = await view.evaluate(() => [localStorage.getItem('cfpanel.download-source.panel'), localStorage.getItem('cfpanel.download-source.cloudflared')]);
      check(saved[0] === 'ghfast' && saved[1] === 'gh-proxy', 'Reload lost independently remembered sources');
    }
    check(errors.length === 0 && sizes.every(size => size.scroll <= size.width), `Errors/overflow ${JSON.stringify({ errors, sizes })}`);
    return { scenario, realProgress: true, sourceMemory: true, reloadsAfterRestart: navigations - before, boundedRestart: true, versionAndReadyGates: true, installs, stateReads, readyReads, sizes, errors };
  } catch (error) { throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}`); }
  finally { await context.close(); }
}
