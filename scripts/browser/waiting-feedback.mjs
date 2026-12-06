export default async function waitingFeedback(page, { baseURL = 'http://127.0.0.1:19129', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], writes = [];
  const time = Date.parse('2026-12-05T10:00:00Z'), startedAt = new Date(time - 5000).toISOString();
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  let reads = 0, rejection = 'invalid_credentials';
  let tasks = [{ taskId: '111111111111111111111111', kind: 'cloudflare.import', targetId: 'cloudflare', state: 'running', phase: 'verifying_authorization', startedAt, changedAt: startedAt, canCancel: true, bytes: 0, total: 0 }];
  let cloudflare = { state: 'authorized', certificatePresent: true, checkedAt: startedAt, stale: false };
  const tunnels = { items: [], checkedAt: startedAt, stale: false };
  await view.clock.install({ time: new Date(time - 1000) });
  await view.clock.pauseAt(new Date(time));
  await view.addInitScript(() => {
    window.__streams = []; window.__intervals = new Map(); window.__visibility = 'visible';
    window.EventSource = class extends EventTarget { constructor() { super(); window.__streams.push(this); } close() {} };
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => window.__visibility });
    const start = window.setInterval, stop = window.clearInterval;
    window.setInterval = (callback, delay, ...args) => { const id = start(callback, delay, ...args); window.__intervals.set(id, delay); return id; };
    window.clearInterval = id => { window.__intervals.delete(id); stop(id); };
  });
  view.on('pageerror', error => errors.push(error.message));
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      writes.push(path);
      check(path === 'cloudflare/cert/import', `Unexpected write: ${path}`);
      return send({ error: { code: rejection, message: 'opaque server diagnostic' } }, rejection === 'task_conflict' ? 409 : 400);
    }
    reads++;
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.4.0', port: 19119, dataDir: '/fixture', startedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '127.0.0.1', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
    if (path === 'cloudflared/status') return send({ installed: true, usable: true, currentVersion: '2026.12.0', platform: 'linux/amd64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'tunnels') return send(tunnels);
    if (path === 'update/sources') return send({ items: [] });
    throw new Error(`Unexpected API: ${path}`);
  });
  const emit = () => view.evaluate(data => window.__streams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: {} });
  const clocks = () => view.evaluate(() => [...window.__intervals.values()].filter(delay => delay === 1000).length);
  try {
    await view.goto(`${baseURL}/logs`);
    await view.getByText('已等待 5.0 秒', { exact: false }).waitFor();
    const before = reads;
    await view.clock.runFor(2000);
    check((await view.locator('.task-duration').innerText()).includes('7.0 秒'), 'Active duration did not advance');
    check(reads === before, 'Waiting clock added a network request');
    check(await clocks() === 1, 'Active task clock is missing or duplicated');
    await view.evaluate(() => { window.__visibility = 'hidden'; document.dispatchEvent(new Event('visibilitychange')); });
    check(await clocks() === 0, 'Hidden page kept its task clock');
    await view.clock.runFor(2000);
    check((await view.locator('.task-duration').innerText()).includes('7.0 秒'), 'Hidden task clock advanced');
    await view.evaluate(() => { window.__visibility = 'visible'; document.dispatchEvent(new Event('visibilitychange')); });
    await view.getByText('已等待 9.0 秒', { exact: false }).waitFor();
    tasks = [{ ...tasks[0], state: 'succeeded', canCancel: false, finishedAt: new Date(time + 3000).toISOString() }];
    await emit();
    await view.getByText('耗时 8.0 秒', { exact: false }).waitFor();
    await view.clock.runFor(2000);
    check((await view.locator('.task-duration').innerText()).includes('8.0 秒') && await clocks() === 0, 'Terminal duration did not freeze');
    tasks = [
      { ...tasks[0], state: 'failed', error: 'cloudflared command failed; verify account permissions and CLI compatibility' },
      { ...tasks[0], taskId: '222222222222222222222222', state: 'failed', error: 'unknown CLI stderr: unauthorized 403' },
      { ...tasks[0], taskId: '333333333333333333333333', state: 'cancelled' },
    ];
    cloudflare = { ...cloudflare, stale: true, error: 'context deadline exceeded' };
    await emit();
    await view.getByText('操作未完成，请查看诊断详情并核对当前状态。', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '取消任务', exact: true }).count() === 0, 'Cancellation gate changed');
    const detail = view.locator('.task-row').nth(1).locator('details');
    await detail.locator('summary').click();
    check(await detail.getByText('unknown CLI stderr: unauthorized 403', { exact: true }).isVisible(), 'Unknown diagnostic was lost');
    await view.getByRole('button', { name: 'Cloudflare 授权', exact: true }).click();
    await view.getByText('远端核验超时，授权是否有效尚不能确定，请检查网络。', { exact: true }).waitFor();
    check(await view.getByText('已授权', { exact: true }).isVisible(), 'Failure removed old authorization');
    for (const code of ['invalid_credentials', 'task_conflict']) {
      rejection = code;
      const buffer = (await view.screenshot()).constructor.from('fixture only');
      await view.locator('input[type=file]').setInputFiles({ name: 'cert.pem', mimeType: 'application/x-pem-file', buffer });
      await view.getByRole('button', { name: '验证并导入', exact: true }).click();
      await view.getByText(code === 'invalid_credentials' ? '证书或隧道凭据格式无效，请检查所选文件。' : '任务冲突或状态已变化，请等待现有任务完成并核对状态。', { exact: true }).waitFor();
      const diagnostic = view.locator('details').filter({ has: view.locator('pre', { hasText: 'opaque server diagnostic' }) });
      await diagnostic.locator('summary').click();
      check(await diagnostic.locator('pre').isVisible(), 'HTTP diagnostic was lost');
    }
    const closeToast = view.getByRole('button', { name: '关闭提示', exact: true });
    if (await closeToast.count()) await closeToast.click();
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      await view.evaluate(() => window.scrollTo(0, 0));
      check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'Feedback page overflow');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/waiting-feedback-${width}.png`, fullPage: true });
    }
    tasks = [{ ...tasks[0], state: 'running', error: undefined, canCancel: true, finishedAt: undefined }];
    await emit();
    await view.getByRole('button', { name: '日志', exact: true }).click();
    check(await clocks() === 1, 'New active task did not restart the clock');
    await view.getByRole('button', { name: '概览', exact: true }).click();
    check(await clocks() === 0, 'Overview kept its removed task list clock');
    await view.getByRole('button', { name: '管理认证', exact: true }).click();
    check(await clocks() === 0, 'Task list unmount leaked its clock');
    check(errors.length === 0 && writes.length === 2, `Feedback fixture errors: ${JSON.stringify({ errors, writes })}`);
    return { activeDuration: true, terminalFrozen: true, hiddenAndUnmountStopped: true, noExtraPoll: true, chineseHTTPAndTask: true, diagnosticPreserved: true, oldAuthorizationPreserved: true, viewports: [390, 1440], errors };
  } finally { await context.close(); }
}
