export default async function platformInstall(page, { baseURL = 'http://127.0.0.1:19119', screenshotDir } = {}) {
  const context = await page.context().browser().newContext(), view = await context.newPage();
  const writes = [], errors = [], dimensions = [], checkedAt = new Date().toISOString();
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const config = { schemaVersion: 1, revision: 1, server: { bind: '0.0.0.0', port: 19119, publicBaseUrl: '' }, cloudflared: { binaryMode: 'managed', checkIntervalHours: 24 }, runtime: { mode: 'process', systemdScope: 'user', autoStartDefault: false }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto', checkIntervalHours: 24 } };
  let platform = 'android/arm64', installed = false;
  view.on('pageerror', error => errors.push(error.message));
  view.on('console', message => { if (message.type() === 'error') errors.push(message.text()); });
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0];
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (request.method() !== 'GET') {
      check(path === 'cloudflared/install', `Unexpected write: ${path}`);
      writes.push({ platform, body: request.postDataJSON() });
      return send({ taskId: '0123456789abcdef01234567', kind: 'cloudflared.install', targetId: 'cloudflared', state: 'queued', phase: 'queued', canCancel: true, startedAt: checkedAt }, 202);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture' });
    if (path === 'status') return send({ version: 'v0.1.0', port: 19119, dataDir: platform.startsWith('windows') ? 'C:\\CFPanel\\data' : '/fixture', startedAt: checkedAt });
    if (path === 'config') return send(config);
    if (path === 'panel-service') return send({ supported: false, installed: false, available: false, enabled: false, bootReady: false, error: '当前环境不支持面板 systemd 服务' });
    if (path === 'cloudflared/status') return send({ installed, usable: installed, currentVersion: installed ? '2026.11.2' : '', platform, binaryMode: 'managed', installMethod: platform.startsWith('android') ? 'pkg' : 'github' });
    if (path === 'cloudflare/status') return send({ state: 'missing', certificatePresent: false });
    if (path === 'tunnels') return send({ items: [], checkedAt, stale: false });
    if (path === 'tasks') return send({ items: [] });
    if (path === 'update/sources') return send({ items: [{ id: 'direct', name: '官方直连' }] });
    if (path === 'cloudflared/update') return send({ current: installed ? '2026.11.2' : '', latest: '2026.12.0', ...(platform.startsWith('android') ? { packageVersion: '2026.12.0-1' } : {}), available: true, installable: true, stale: false, checkedAt });
    if (path === 'cloudflared/releases') { check(!platform.startsWith('android'), 'Termux fetched GitHub releases'); return send({ items: [{ tag_name: '2026.12.0' }] }); }
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    for (platform of ['android/arm64', 'windows/amd64', 'windows/arm64']) {
      for (const width of [320, 390, 768, 1440]) {
        installed = width !== 320;
        await view.setViewportSize({ width, height: width <= 390 ? 720 : 900 });
        await view.goto(`${baseURL}/cloudflared`);
        await view.getByRole('heading', { name: 'cloudflared', exact: true, level: 1 }).waitFor();
        if (platform.startsWith('android')) {
          await view.getByRole('heading', { name: 'Termux 软件包', exact: true }).waitFor();
          check(await view.getByRole('combobox').count() === 0, 'Termux exposes GitHub version/source controls');
        } else {
          await view.getByRole('heading', { name: '官方版本', exact: true }).waitFor();
          check(await view.locator('.download-choices button').count() === 2, 'Windows version/source controls are missing');
        }
        await view.getByRole('button', { name: '检查更新', exact: true }).click();
        await view.getByRole('button', { name: installed ? '更新 cloudflared' : platform.startsWith('android') ? '安装 cloudflared' : '下载 cloudflared', exact: true }).click();
        const dialog = view.getByRole('dialog', { name: '安装 cloudflared', exact: true });
        await dialog.waitFor();
        if (platform.startsWith('android')) {
          await dialog.getByText('2026.12.0-1', { exact: true }).waitFor();
          await dialog.getByText('软件包更新不支持自动降级', { exact: false }).waitFor();
        }
        const geometry = await dialog.evaluate(element => {
          const close = element.querySelector('.editor-heading button').getBoundingClientRect();
          return { scroll: document.documentElement.scrollWidth, width: innerWidth, closeVisible: close.top >= 0 && close.bottom <= innerHeight, bodyWidth: element.querySelector('.editor-body').clientWidth, bodyScroll: element.querySelector('.editor-body').scrollWidth };
        });
        check(geometry.scroll <= width && geometry.closeVisible && geometry.bodyScroll <= geometry.bodyWidth, `Platform dialog overflow: ${JSON.stringify(geometry)}`);
        dimensions.push({ platform, width });
        if (screenshotDir && [390, 1440].includes(width)) await view.screenshot({ path: `${screenshotDir}/${platform.replace('/', '-')}-${width}.png`, fullPage: true });
        await dialog.getByRole('checkbox', { name: '更新后恢复原运行隧道', exact: true }).uncheck();
        check(await dialog.getByRole('button', { name: '确认安装', exact: true }).isDisabled(), 'Keeping stopped did not require confirmation');
        await dialog.getByRole('checkbox', { name: '确认原运行隧道在更新后保持停止', exact: true }).check();
        await dialog.getByRole('button', { name: '确认安装', exact: true }).click();
        await dialog.waitFor({ state: 'hidden' });
        await view.getByRole('status').getByText('安装任务已创建', { exact: true }).waitFor();
        const write = writes.at(-1);
        check(write.body.restartRunning === false && write.body.confirmStopped === true && write.body.source === 'direct', 'Confirmation options were lost');
        check(platform.startsWith('android') ? write.body.version === '' && write.body.packageVersion === '2026.12.0-1' : write.body.version === '2026.12.0' && !('packageVersion' in write.body), 'Platform installation request is incorrect');
      }
      await view.goto(`${baseURL}/settings`);
      await view.getByRole('heading', { name: '设置', exact: true, level: 1 }).waitFor();
      await view.getByText('当前环境不支持面板 systemd 服务', { exact: true }).waitFor();
      const systemd = view.locator('option[value="systemd"]');
      await systemd.waitFor({ state: 'attached' });
      check(await systemd.evaluate(element => element.disabled && element.textContent.includes('当前平台不可用')), `Non-Linux systemd was enabled on ${platform}`);
    }
    check(writes.length === 12 && errors.length === 0, `Platform errors: ${JSON.stringify({ writes, errors })}`);
    return { termuxPkgPinned: true, windowsVersions: true, stopConfirmation: true, nonLinuxSystemdDisabled: true, dimensions, errors };
  } finally { await context.close(); }
}
