export default async function historicalErrors(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], sizes = [];
  view.setDefaultTimeout(5000);
  const now = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555';
  const rollbackError = '新版本健康检查失败，已恢复旧程序: systemd panel readiness timed out; inspect journalctl for cfpanel.service';
  const remoteError = '历史远端查询失败 fixture', dnsError = '历史 DNS 查询失败 fixture';
  const runtimeError = 'fixture previous runtime failure', authError = '历史授权检测失败 fixture';
  const oldUpdate = { id: 'old-update', phase: 'rolled_back', version: 'v0.9.0', error: rollbackError, startedAt: now, changedAt: now, finishedAt: now, bytes: 4096, total: 4096 };
  let update = { ...oldUpdate }, historyFailure = false, historyReads = 0;
  const account = { id: 'legacy', name: 'Fixture', revision: 1, state: 'unknown', certificatePresent: true, checkedAt: now, stale: true, error: authError };
  const tunnel = { id, name: 'history-fixture', ownership: 'managed', revision: 1, originUrl: 'http://localhost:80', protocol: 'auto', localConfigState: 'valid', localRuntimeState: 'running', runtimeMode: 'process', remoteState: 'connected', connections: 1, autoStart: false, credentialsPresent: true, lastError: runtimeError };
  const snapshot = { items: [tunnel], checkedAt: now, stale: true, error: remoteError, dnsError };
  const tasks = [
    { taskId: 'remote', kind: 'cloudflare.refresh', targetId: 'cloudflare', error: remoteError, result: { dnsError } },
    { taskId: 'auth', kind: 'cloudflare.import', targetId: 'cloudflare', error: authError },
  ].map(task => ({ ...task, state: 'failed', phase: 'done', startedAt: now, finishedAt: now, canCancel: false, bytes: 0, total: 0 }));
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const navigate = async name => {
    if (await view.getByRole('button', { name: '打开导航', exact: true }).isVisible()) await view.getByRole('button', { name: '打开导航', exact: true }).click();
    await view.getByRole('navigation', { name: '主导航' }).getByRole('button', { name, exact: true }).click();
  };
  const dismiss = async () => { const close = view.getByRole('button', { name: '关闭提示', exact: true }); if (await close.count()) await close.click(); };
  const sync = async () => {
    const response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/state'));
    await view.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
    await response;
  };
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      check(path === 'tunnels/refresh/automatic', `Unexpected write: ${path}`);
      return send({ retryAfterSeconds: 300 });
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.9.0', port: 19119, dataDir: '/fixture', startedAt: now });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'stable' } });
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, platform: 'linux/amd64', currentVersion: '2026.12.0', binaryMode: 'managed' });
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'cloudflare/status') return send(account);
    if (path === 'cloudflare/accounts') return send({ items: [account] });
    if (path === 'tunnels') return send(snapshot);
    if (path === `tunnels/${id}/logs`) return send({ lines: [runtimeError], lastError: runtimeError });
    if (path === 'update/sources' || path === 'panel-update/sources') return send({ items: [{ id: 'direct', name: 'GitHub 直连' }] });
    if (path === 'panel-update/state') return send(update);
    if (path === 'panel-update/history') {
      historyReads++;
      return historyFailure ? send({ error: { message: 'fixture history temporarily unavailable' } }, 503) : send({ items: update.id === oldUpdate.id ? [oldUpdate] : [update, oldUpdate] });
    }
    throw new Error(`Unexpected fixture API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/panel-update`);
    await view.getByText('空闲', { exact: true }).waitFor();
    check(await view.locator('.toast, .panel-download-progress').count() === 0, 'History replayed a toast or download progress');
    for (const text of [rollbackError, '已回滚', '更新目标', '旧版本已恢复']) check(!(await view.locator('main').innerText()).includes(text), `Historical panel state is still visible: ${text}`);
    await view.reload(); await view.getByText('空闲', { exact: true }).waitFor();
    check(await view.locator('main [role="alert"], .toast').count() === 0, 'Reload brought back historical error');
    for (const name of ['概览', '隧道管理', 'Cloudflare 授权']) {
      await navigate(name);
      check(await view.locator('main [role="alert"], main details, .toast').count() === 0, `Cached error leaked onto ${name}`);
    }
    account.state = 'invalid'; account.error = '当前证书无效 fixture';
    await view.reload(); await view.getByText(account.error, { exact: true }).waitFor();
    check(await view.getByText('证书无效', { exact: true }).isVisible(), 'Current invalid authorization was hidden');
    account.state = 'authorized'; delete account.error;
    await navigate('隧道管理');
    await view.getByRole('button', { name: '查看隧道', exact: true }).click();
    check(!(await view.getByRole('dialog').innerText()).includes(runtimeError), 'Healthy tunnel still shows past runtime failure');
    await view.getByRole('dialog').getByRole('button', { name: '日志', exact: true }).click();
    await view.getByRole('dialog').locator('pre').filter({ hasText: runtimeError }).waitFor();
    await view.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click();
    await navigate('日志');
    await view.getByRole('tab', { name: /^面板更新/ }).click();
    await view.getByText(rollbackError, { exact: true }).waitFor();
    await view.getByLabel('日志状态筛选').selectOption('attention');
    check(await view.locator('.task-row').count() === 1 && await view.getByText('已回滚', { exact: true }).count() > 0, 'Rollback was lost from attention filter');
    await view.locator('.task-result summary').click();
    check((await view.locator('.task-result pre').innerText()).includes('rolled_back'), 'Original update JSON is unavailable');
    check(await view.getByRole('button', { name: /取消任务|核验并恢复/ }).count() === 0, 'Update history incorrectly exposes task mutation controls');
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 960 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/history-logs-${width}.png`, fullPage: true });
    }
    const refresh = view.getByRole('button', { name: '刷新', exact: true });
    historyFailure = true;
    let response = view.waitForResponse(response => response.url().endsWith('/api/panel-update/history'));
    await refresh.click(); await response;
    await view.getByText(/面板更新日志读取失败/).waitFor();
    check(await view.locator('.task-row').count() === 1, 'Transient log fetch failure erased history');
    historyFailure = false;
    await view.getByRole('button', { name: '重试读取更新日志', exact: true }).click();
    await view.getByText(/面板更新日志读取失败/).waitFor({ state: 'hidden' });
    await dismiss();
    await view.getByRole('tab', { name: /^隧道/ }).click();
    await view.getByText(remoteError, { exact: true }).waitFor();
    check(await view.getByText(dnsError, { exact: true }).isVisible(), 'DNS failure missing from logs');
    await view.getByRole('tab', { name: /^授权/ }).click();
    check(await view.getByText(authError, { exact: true }).isVisible(), 'Authorization failure missing from logs');
    update = { id: 'new-update', phase: 'downloading', version: 'v0.12.2', startedAt: now, changedAt: now, bytes: 2048, total: 4096 };
    await navigate('面板更新');
    await view.getByRole('progressbar', { name: 'CFPanel 下载进度' }).waitFor();
    check(await view.getByRole('button', { name: '更新 CFPanel', exact: true }).isDisabled(), 'Active update lost its install guard');
    update = { ...update, phase: 'failed', error: '本次更新失败 fixture', finishedAt: now };
    await sync();
    await view.locator('.toast').getByText(update.error, { exact: true }).waitFor();
    await view.getByText('空闲', { exact: true }).waitFor();
    check(await view.locator('main [role="alert"], .panel-download-progress').count() === 0, 'Finished update left stale error/progress');
    await dismiss(); await sync();
    check(await view.locator('.toast').count() === 0, 'Repeated terminal poll notified again');
    await view.reload(); await view.getByText('空闲', { exact: true }).waitFor();
    check(await view.locator('.toast').count() === 0, 'Reload replayed failure toast');
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 960 });
      sizes.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/history-panel-${width}.png`, fullPage: true });
    }
    await navigate('日志'); await view.getByRole('tab', { name: /^面板更新/ }).click();
    await view.getByText(update.error, { exact: true }).waitFor();
    check(await view.locator('.task-row').count() === 2, 'New result overwrote old result');
    update = { ...update, phase: 'interrupted', recoveryPending: true };
    await navigate('面板更新');
    await view.getByText(/更新恢复尚未完成/).waitFor();
    check(await view.getByRole('button', { name: '检查更新', exact: true }).isDisabled(), 'Pending recovery was hidden or unblocked');
    check(errors.length === 0 && sizes.every(size => size.scroll <= size.width), `Runtime errors or overflow: ${JSON.stringify({ errors, sizes })}`);
    return { historicalErrorsOnlyInLogs: true, reloadSilent: true, currentInvalidStatePreserved: true, recoveryGuardPreserved: true, activeProgressPreserved: true, terminalToastOnce: true, logRetry: true, historyReads, sizes, errors };
  } catch (error) { throw new Error(`${error.message}\nPage: ${await view.locator('body').innerText()}`); }
  finally { await context.close(); }
}
