export default async function panelUpdateState(page, { baseURL = 'http://127.0.0.1:19129', scenario = 'check', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], expectedNetworkErrors = [], writes = [];
  view.setDefaultTimeout(5000);
  const checkedAt = new Date().toISOString();
  let currentVersion = 'v0.2.0', checkMode = 'fresh', state = { id: '', phase: '', changedAt: checkedAt };
  let mutationMode = 'accepted', holdNextState = false, heldState, heldReady, statusFailures = 0, stateReads = 0, checkReads = 0, maxStateInFlight = 0;
  const stateInFlight = new Set();
  const holdState = () => { holdNextState = true; return new Promise(resolve => { heldReady = resolve; }); };
  const info = () => ({ current: currentVersion, latest: 'v0.3.0', target: 'linux-arm64', available: currentVersion !== 'v0.3.0', installable: currentVersion !== 'v0.3.0', checkedAt, stale: false });
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => {
    if (message.type() !== 'error') return;
    if (message.text().includes('503 (Service Unavailable)') || message.text().includes('net::ERR_FAILED')) expectedNetworkErrors.push(message.text());
    else errors.push(message.text());
  });
  view.on('request', request => {
    if (!request.url().endsWith('/api/panel-update/state')) return;
    stateInFlight.add(request); maxStateInFlight = Math.max(maxStateInFlight, stateInFlight.size);
  });
  view.on('requestfinished', request => stateInFlight.delete(request));
  view.on('requestfailed', request => stateInFlight.delete(request));
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  if (scenario === 'polling') await view.clock.install({ time: new Date(checkedAt) });
  await view.route('**/readyz', route => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ ready: true }) }));
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      const body = request.postDataJSON(); writes.push({ path, body, headers: request.headers() });
      check(scenario === 'polling' && path === 'panel-update/install' && body.version === 'v0.3.0' && body.confirmRestart === true && request.headers()['x-csrf-token'] === 'fixture-csrf', `Unexpected mutation: ${path}`);
      state = { id: writes.length === 1 ? '111111111111111111111111' : '222222222222222222222222', phase: 'downloading', version: 'v0.3.0', changedAt: new Date().toISOString() };
      if (mutationMode === 'lost') return route.abort('failed');
      return send(state, 202);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') {
      if (statusFailures > 0) { statusFailures--; return send({ error: { code: 'status_unavailable', message: 'fixture status unavailable' } }, 503); }
      return send({ version: currentVersion, port: 19119, configuredPort: 19119, dataDir: '/fixture', startedAt: checkedAt });
    }
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } });
    if (path === 'cloudflared/status') return send({ installed: false, usable: false, platform: 'linux/arm64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send({ state: 'missing', certificatePresent: false, checkedAt, stale: true });
    if (path === 'cloudflare/accounts') return send({ items: [] });
    if (path === 'tunnels') return send({ items: [], checkedAt, stale: true });
    if (path === 'tasks') return send({ items: [] });
    if (path === 'update/sources' || path === 'panel-update/sources') return send({ items: [{ id: 'direct', name: 'GitHub 直连' }] });
    if (path === 'panel-update/state') {
      stateReads++;
      if (holdNextState) { holdNextState = false; heldState = { route, snapshot: { ...state } }; heldReady(); return; }
      return send(state);
    }
    if (path === 'panel-update') {
      checkReads++;
      if (checkMode === 'failed') return send({ error: { code: 'release_check', message: 'fixture release check unavailable' } }, 503);
      return send({ ...info(), ...(checkMode === 'stale' ? { stale: true } : {}), ...(checkMode === 'error' ? { error: 'fixture embedded check error' } : {}), ...(checkMode === 'mismatch' ? { current: 'v0.1.0' } : {}) });
    }
    if (path === 'panel-update/releases') return send({ items: [{ tag_name: 'v0.3.0', body: 'CFPanel 状态同步更新', published_at: checkedAt }] });
    throw new Error(`Unexpected fixture API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/panel-update`);
    const query = view.getByRole('button', { name: '检查更新', exact: true });
    const install = view.getByRole('button', { name: '更新 CFPanel', exact: true });
    await query.waitFor({ timeout: 10000 });
    if (scenario === 'polling') {
      await view.getByText('空闲', { exact: true }).waitFor();
      await query.click();
      await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '更新 CFPanel').disabled);
      await install.click(); await view.getByRole('checkbox').check();
      let started = holdState();
      await view.clock.runFor(6000); await started;
      check(!!heldState, 'Idle updater did not poll state');
      const stale = heldState; heldState = undefined;
      await view.getByRole('button', { name: '确认更新', exact: true }).click();
      await view.getByRole('status').getByText('更新已开始，CFPanel 将重启', { exact: true }).waitFor();
      await stale.route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(stale.snapshot) });
      await view.getByText('下载更新包', { exact: true }).waitFor();
      check(await view.locator('dialog').count() === 0 && await query.isDisabled(), 'Late idle snapshot reverted accepted update');
      state = { ...state, phase: 'failed', error: 'fixture update prepare failed' };
      let response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/state'));
      await view.clock.runFor(1000); await response;
      await view.locator('.toast').getByText('操作未完成，请查看诊断详情并核对当前状态。', { exact: true }).waitFor();
      await view.getByText('空闲', { exact: true }).waitFor();
      check(await install.isDisabled(), 'Failed update retained old checked candidate');
      await query.click();
      await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '更新 CFPanel').disabled);
      await install.click(); await view.getByRole('checkbox').check();
      mutationMode = 'lost'; await view.getByRole('button', { name: '确认更新', exact: true }).click();
      await view.getByText('下载更新包', { exact: true }).waitFor();
      check(await view.locator('dialog').count() === 0 && writes.length === 2, 'Lost accepted POST did not recover from read-only state');
      started = holdState();
      await view.clock.runFor(1000); await started;
      const before = stateReads, timedOut = heldState; heldState = undefined;
      await view.clock.runFor(3000);
      check(stateReads === before && maxStateInFlight === 1, 'Updater issued overlapping polls while state request stalled');
      await view.clock.runFor(7000);
      await view.getByText('更新状态暂不可用，正在重连', { exact: true }).waitFor();
      check(await view.getByText('状态待同步', { exact: true }).isVisible() && await install.isDisabled(), 'Timed-out state was still presented as connected/installable');
      await timedOut.route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(timedOut.snapshot) });
      state = { ...state, phase: 'succeeded', error: undefined }; currentVersion = 'v0.3.0'; checkMode = 'failed'; statusFailures = 1;
      const navigation = view.waitForEvent('framenavigated', frame => frame === view.mainFrame());
      response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/state'));
      await view.clock.runFor(1000); await response;
      await view.clock.runFor(1000); await navigation;
      await view.getByText('空闲', { exact: true }).waitFor();
      check((await view.locator('.section').first().innerText()).includes('v0.3.0') && await install.isDisabled(), 'Completion depended on GitHub or retained old current/candidate');
      await view.evaluate(() => { Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' }); document.dispatchEvent(new Event('visibilitychange')); });
      const readsBeforeHidden = stateReads;
      await view.clock.runFor(15000);
      check(stateReads === readsBeforeHidden, 'Hidden updater continued polling');
      state = { id: '333333333333333333333333', phase: 'rollback', version: 'v0.4.0', changedAt: checkedAt };
      response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/state'));
      await view.evaluate(() => { Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' }); document.dispatchEvent(new Event('visibilitychange')); });
      await response;
      await view.getByText('正在回滚', { exact: true }).waitFor();
      state = { ...state, phase: 'rolled_back' }; currentVersion = 'v0.2.0';
      response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/state'));
      await view.clock.runFor(1000); await response;
      await view.getByRole('status').getByText('CFPanel 已回滚至旧版本', { exact: true }).waitFor();
      check((await view.locator('.section').first().innerText()).includes('v0.2.0'), 'Rollback displayed target instead of actual current');
      started = holdState();
      await view.clock.runFor(6000); await started;
      const leaving = heldState, countBeforeLeave = stateReads; heldState = undefined;
      await view.getByRole('button', { name: '概览', exact: true }).click();
      await leaving.route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(leaving.snapshot) });
      await view.clock.runFor(15000);
      check(stateReads === countBeforeLeave && maxStateInFlight === 1 && errors.length === 0, `Unmount restarted polls or browser errors occurred: ${JSON.stringify({ stateReads, countBeforeLeave, maxStateInFlight, errors })}`);
      return { scenario, idleObserved: true, lostAcceptedPostRecovered: true, lateStateIgnored: true, singleFlight: true, timeoutRecoverable: true, terminalVersionRetried: true, successReloaded: true, actualVersionWithoutMetadata: true, foregroundResumed: true, rollbackObserved: true, unmountStoppedPolling: true, stateReads, checkReads, maxStateInFlight, writes: writes.length, errors, expectedNetworkErrors };
    }
    await query.click();
    await view.getByText('v0.3.0', { exact: true }).waitFor();
    check(await install.isEnabled(), 'Fresh checked update cannot be installed');
    checkMode = 'failed'; await query.click();
    await view.getByText('暂时无法检查更新，保留上次结果，稍后自动重试。', { exact: true }).waitFor();
    check(await view.getByText('v0.3.0', { exact: true }).isVisible(), 'Failed check erased the last successful result');
    check(await install.isDisabled(), 'Failed check retained previous installable candidate');
    for (const mode of ['stale', 'error', 'mismatch']) {
      checkMode = mode;
      const response = view.waitForResponse(response => response.url().endsWith('/api/panel-update'));
      await query.click(); await response;
      await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '检查更新').disabled);
      check(await install.isDisabled(), `${mode} candidate remains installable`);
    }
    checkMode = 'fresh'; await query.click();
    await view.getByText('v0.3.0', { exact: true }).waitFor();
    await view.waitForFunction(() => !Array.from(document.querySelectorAll('button')).find(button => button.textContent.trim() === '更新 CFPanel').disabled);
    await install.click();
    check(await view.getByRole('button', { name: '确认更新', exact: true }).isDisabled(), 'Restart confirmation was omitted');
    const dimensions = [];
    for (const width of [320, 390, 768, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth, dialogWidth: document.querySelector('dialog').clientWidth, dialogScroll: document.querySelector('dialog').scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/panel-update-${width}.png`, fullPage: true });
    }
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    check(dimensions.every(size => size.scroll <= size.width && size.dialogScroll <= size.dialogWidth), 'Panel update confirmation overflow');
    check(writes.length === 0 && errors.length === 0 && expectedNetworkErrors.length === 1, `Unexpected requests/errors: ${JSON.stringify({ writes, errors, expectedNetworkErrors })}`);
    return { scenario, failedCheckInvalidated: true, staleRejected: true, embeddedErrorRejected: true, currentMismatchRejected: true, confirmationRequired: true, dimensions, errors, expectedNetworkErrors };
  } finally { await context.close(); }
}
