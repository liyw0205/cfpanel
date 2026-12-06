export default async function importRefresh(page, { baseURL = 'http://127.0.0.1:19139', screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [];
  const checkedAt = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555';
  let tasks = [{ taskId: '111111111111111111111111', kind: 'cloudflare.import', targetId: 'cloudflare', state: 'running', phase: 'verifying_authorization', startedAt: checkedAt, canCancel: true }];
  let cloudflare = { state: 'unverified', certificatePresent: true, checkedAt, stale: true };
  let tunnels = { items: [], checkedAt, stale: false }, reads = 0;
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => {
    window.__importStreams = [];
    window.EventSource = class extends EventTarget {
      constructor(url) { super(); this.url = url; window.__importStreams.push(this); }
      close() {}
    };
  });
  await view.route('**/api/**', async route => {
    const path = route.request().url().split('/api/')[1].split('?')[0];
    const send = data => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(data) });
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.2.0', port: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
    if (path === 'cloudflared/status') return send({ usable: true, installed: true, platform: 'linux/amd64', currentVersion: '2026.12.0', binaryMode: 'managed' });
    if (path === 'tasks') { reads++; return send({ items: tasks }); }
    if (path === 'update/sources') return send({ items: [] });
    if (path === 'cloudflare/status') return send(cloudflare);
    if (path === 'tunnels') return send(tunnels);
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/cloudflare`);
    await view.getByRole('heading', { name: '账户授权', exact: true }).waitFor();
    check(await view.locator('.task-row').count() === 0, 'Authorization tasks are still on the business page');
    tasks = [{ ...tasks[0], state: 'succeeded', phase: 'saving_authorization', canCancel: false }];
    cloudflare = { ...cloudflare, state: 'authorized', stale: false };
    await view.getByText('已授权', { exact: true }).waitFor({ timeout: 8000 });
    await view.getByRole('status').getByText('授权证书导入成功', { exact: true }).waitFor();
    check(reads > 1, 'Silent SSE stall did not poll task state');
    tasks = [{ taskId: '222222222222222222222222', kind: 'tunnel.credentials', targetId: id, state: 'running', phase: 'verifying_tunnel_credentials', startedAt: checkedAt, canCancel: true }];
    tunnels = { ...tunnels, items: [{ id, name: 'fixture', ownership: 'remote_only', revision: 1, localConfigState: 'missing_credentials', localRuntimeState: 'stopped', remoteState: 'disconnected', credentialsPresent: false, originUrl: '', protocol: 'auto' }] };
    const emit = () => view.evaluate(data => window.__importStreams.at(-1).dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) })), { tasks, cloudflare, tunnels, update: {} });
    await emit();
    await view.getByRole('button', { name: '隧道管理', exact: true }).click();
    await view.getByRole('button', { name: '查看隧道', exact: true }).click();
    tasks = [{ ...tasks[0], state: 'succeeded', phase: 'saving_tunnel_credentials', canCancel: false }];
    tunnels = { ...tunnels, items: [{ ...tunnels.items[0], ownership: 'managed', revision: 2, localConfigState: 'valid', credentialsPresent: true, originUrl: 'http://localhost:80' }] };
    await view.getByText('就绪', { exact: true }).waitFor({ timeout: 8000 });
    await view.getByRole('status').getByText('隧道凭据导入成功', { exact: true }).waitFor();
    await view.getByRole('button', { name: '关闭', exact: true }).click();
    check(await view.getByRole('button', { name: '启动隧道', exact: true }).isEnabled(), 'Credential completion left start disabled');
    await emit();
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      check(await view.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'Import view overflow');
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/import-refresh-${width}.png`, fullPage: true });
    }
    check(errors.length === 0, `Page errors: ${JSON.stringify(errors)}`);
    return { silentSSEFallback: true, authorizationUpdated: true, credentialsUpdated: true, reads, errors };
  } finally { await context.close(); }
}
