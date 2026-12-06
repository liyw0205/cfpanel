export default async function cloudflaredUpdateState(page, { baseURL = 'http://127.0.0.1:19129', scenario = 'check', platform = 'linux/arm64', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], expectedNetworkErrors = [], writes = [];
  const checkedAt = new Date().toISOString(), taskId = '111111111111111111111111';
  const pkg = platform.startsWith('android');
  let current = '2026.11.2', checkMode = 'fresh', tasks = [], statusReads = 0, checkReads = 0;
  let holdNextStatus = false, heldStatus, heldReady, statusFailures = 0, maxStatusInFlight = 0, loggedOut = false;
  const statusInFlight = new Set();
  view.on('request', request => { if (request.url().endsWith('/api/cloudflared/status')) { statusInFlight.add(request); maxStatusInFlight = Math.max(maxStatusInFlight, statusInFlight.size); } });
  view.on('requestfinished', request => statusInFlight.delete(request));
  view.on('requestfailed', request => statusInFlight.delete(request));
  const holdStatus = () => { holdNextStatus = true; return new Promise(resolve => { heldReady = resolve; }); };
  const binary = () => ({ installed: true, usable: true, currentVersion: current, platform, binaryMode: 'managed', installMethod: pkg ? 'pkg' : 'github' });
  const info = () => ({ current, latest: '2026.12.0', ...(pkg ? { packageVersion: '2026.12.0-1' } : {}), available: current !== '2026.12.0', installable: current !== '2026.12.0', stale: false, checkedAt });
  const cloudflare = { state: 'missing', certificatePresent: false, checkedAt, stale: true };
  const tunnels = { items: [], checkedAt, stale: false };
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => {
    if (message.type() !== 'error') return;
    if (message.text() === 'Failed to load resource: the server responded with a status of 503 (Service Unavailable)') expectedNetworkErrors.push(message.text());
    else errors.push(message.text());
  });
  await view.addInitScript(() => {
    window.__binaryStreams = [];
    window.EventSource = class extends EventTarget {
      constructor() { super(); window.__binaryStreams.push(this); }
      close() {}
    };
  });
  if (scenario === 'completion') await view.clock.install({ time: new Date(checkedAt) });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      if (path === 'auth/logout') { check(request.headers()['x-csrf-token'] === 'fixture-csrf', 'Logout lost CSRF'); loggedOut = true; return send({ ok: true }); }
      const body = request.postDataJSON(); writes.push({ path, body, key: request.headers()['idempotency-key'] });
      check(path === 'cloudflared/install' && request.headers()['x-csrf-token'] === 'fixture-csrf' && /^[a-f0-9]{32}$/.test(request.headers()['idempotency-key']), `Unexpected write: ${path}`);
      check(body.restartRunning === false && body.confirmStopped === true && body.source === 'direct', 'Install lost explicit stopped confirmation');
      check(pkg ? body.version === '' && body.packageVersion === '2026.12.0-1' : body.version === '2026.12.0' && !body.packageVersion, 'Install lost platform version contract');
      tasks = [{ taskId, kind: 'cloudflared.install', targetId: 'cloudflared', state: 'queued', phase: 'queued', startedAt: checkedAt, canCancel: true }];
      return send(tasks[0], 202);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.2.0', port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } });
    if (path === 'cloudflared/status') {
      statusReads++;
      if (holdNextStatus) { holdNextStatus = false; heldStatus = { route, snapshot: binary() }; heldReady(); return; }
      if (statusFailures > 0) { statusFailures--; return send({ error: { code: 'status_unavailable', message: 'fixture local binary status unavailable' } }, 503); }
      return send(binary());
    }
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(tunnels);
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'update/sources') return send({ items: [{ id: 'direct', name: 'GitHub 直连' }] });
    if (path === 'cloudflared/releases') return send({ items: [{ tag_name: '2026.12.0' }] });
    if (path === 'cloudflared/update') {
      checkReads++;
      if (checkMode === 'failed') return send({ error: { code: 'release_check', message: 'fixture cloudflared check unavailable' } }, 503);
      return send({ ...info(), ...(checkMode === 'stale' ? { stale: true } : {}), ...(checkMode === 'error' ? { error: 'fixture embedded error' } : {}), ...(checkMode === 'mismatch' ? { current: '2026.10.0' } : {}), ...(checkMode === 'unavailable' ? { available: false, installable: true } : {}) });
    }
    throw new Error(`Unexpected fixture API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/cloudflared`);
    const query = view.getByRole('button', { name: '检查更新', exact: true });
    const install = view.getByRole('button', { name: '更新 cloudflared', exact: true });
    await query.waitFor({ timeout: 10000 });
    await query.click();
    await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '更新 cloudflared').disabled);
    if (scenario === 'check') {
      checkMode = 'failed'; await query.click();
      await view.getByText('检查发布版本失败，请检查版本和网络。', { exact: true }).waitFor();
      check(await install.isDisabled(), 'Failed cloudflared check retained old installable candidate');
      await view.evaluate(data => window.__binaryStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: info() });
      check(await install.isDisabled(), 'Old SSE candidate undid failed manual check');
      if (!pkg) {
        await view.getByRole('button', { name: '最新稳定版', exact: true }).click();
        await view.getByRole('dialog', { name: '选择版本', exact: true }).waitFor();
        await view.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click();
        await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '检查更新').disabled);
        await view.evaluate(data => window.__binaryStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: info() });
        check(await install.isDisabled(), 'Release list cleared failed-check installation guard');
      }
      for (const mode of ['stale', 'error', 'mismatch', 'unavailable']) {
        checkMode = mode;
        await query.click();
        await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '检查更新').disabled);
        check(await install.isDisabled(), `${mode} cloudflared candidate remained installable`);
      }
      checkMode = 'fresh'; await query.click();
      await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '更新 cloudflared').disabled);
      await install.click();
      const dialog = view.getByRole('dialog', { name: '安装 cloudflared', exact: true });
      await dialog.getByRole('checkbox', { name: '更新后恢复原运行隧道', exact: true }).uncheck();
      check(await dialog.getByRole('button', { name: '确认安装', exact: true }).isDisabled(), 'Stopped confirmation omitted');
      const dimensions = [];
      for (const width of [320, 390, 768, 1440]) {
        await view.setViewportSize({ width, height: 900 });
        dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth, dialogScroll: document.querySelector('dialog').scrollWidth })));
        if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/cloudflared-check-${pkg ? 'pkg' : 'github'}-${width}.png`, fullPage: true });
      }
      check(dimensions.every(size => size.scroll <= size.width && size.dialogScroll <= size.dialogWidth) && writes.length === 0 && errors.length === 0, `Unexpected overflow/writes/errors: ${JSON.stringify({ dimensions, writes, errors })}`);
      return { scenario, platform, failedCheckRejected: true, lateSSERejected: true, staleErrorCurrentAvailableGuarded: true, stoppedConfirmation: true, dimensions, errors, expectedNetworkErrors };
    }
    await install.click();
    const dialog = view.getByRole('dialog', { name: '安装 cloudflared', exact: true });
    await dialog.getByRole('checkbox', { name: '更新后恢复原运行隧道', exact: true }).uncheck();
    await dialog.getByRole('checkbox', { name: '确认原运行隧道在更新后保持停止', exact: true }).check();
    const started = holdStatus();
    await dialog.getByRole('button', { name: '确认安装', exact: true }).click();
    await started;
    check(await view.locator('dialog').count() === 0, 'Accepted install waited for slow local status before closing');
    await view.getByText('排队中', { exact: true }).waitFor();
    current = '2026.12.0'; checkMode = 'failed';
    tasks = [{ ...tasks[0], state: 'succeeded', phase: 'restoring_running_tunnels', canCancel: false, finishedAt: checkedAt }];
    await view.clock.runFor(6000);
    await view.getByText('已完成', { exact: true }).waitFor();
    const old = heldStatus; heldStatus = undefined;
    statusFailures = 1;
    await old.route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(old.snapshot) });
    await view.getByText('本地版本暂不可用，正在重新检测', { exact: true }).waitFor({ timeout: 1500 });
    check(await install.isDisabled() && await query.isDisabled(), 'Unconfirmed local version remained installable');
    await view.clock.runFor(2000);
    await view.getByText('2026.12.0', { exact: true }).waitFor({ timeout: 1500 });
    check((await view.locator('.section').first().innerText()).includes('2026.12.0'), 'Silent SSE completion left old cloudflared version');
    check(await install.isDisabled() && checkReads === 1 && writes.length === 1, 'Completion rechecked metadata or retained old candidate');
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'Completed update overflow');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/cloudflared-complete-${pkg ? 'pkg' : 'github'}-${width}.png`, fullPage: true });
    }
    current = '2026.11.2'; tasks = [{ ...tasks[0], taskId: '222222222222222222222222', state: 'failed', result: { rolledBack: true }, error: 'fixture update rollback' }];
    const leaving = holdStatus();
    await view.evaluate(data => window.__binaryStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: {} });
    await leaving;
    const cancelled = heldStatus, readsBeforeLogout = statusReads;
    await view.getByRole('button', { name: '退出登录', exact: true }).click();
    await view.getByRole('heading', { name: '登录 CFPanel', exact: true }).waitFor();
    await cancelled.route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(cancelled.snapshot) });
    await view.clock.runFor(15000);
    check(loggedOut && statusReads === readsBeforeLogout && maxStatusInFlight === 1 && errors.length === 0 && expectedNetworkErrors.length === 1, `Logout/retry/status overlap errors: ${JSON.stringify({ loggedOut, statusReads, readsBeforeLogout, maxStatusInFlight, errors, expectedNetworkErrors })}`);
    return { scenario, platform, acceptedTaskImmediate: true, silentSSEVersionSynced: true, lateStatusRejected: true, statusRetried: true, singleFlight: true, logoutStoppedReads: true, noMetadataDependency: true, writes: writes.length, statusReads, checkReads, maxStatusInFlight, errors, expectedNetworkErrors };
  } finally { await context.close(); }
}
