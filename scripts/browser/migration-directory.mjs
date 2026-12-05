export default async function migrationDirectory(page, { baseURL = 'http://127.0.0.1:19139', folderPath, screenshotDir } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 900 } });
  const view = await context.newPage(), errors = [], writes = [], browsed = [];
  const checkedAt = new Date().toISOString(), id = '11111111-2222-4333-8444-555555555555', uploadId = '333333333333333333333333';
  const windows = 'C:\\Users\\测试用户\\.cloudflared', linux = '/home/user/.cloudflared';
  const item = { id, configFile: 'site.yml', originUrl: 'http://localhost:8080', protocol: 'http2', credentialsPresent: true, credentialsValid: true, ingressRules: 0, adoptable: true, fingerprint: 'a'.repeat(64), unitState: 'not_applicable' };
  let tasks = [], uploads = 0;
  const check = (condition, message) => { if (!condition) throw new Error(message); };
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.EventSource = class extends EventTarget { close() {} }; });
  await view.route('**/api/**', async route => {
    const request = route.request(), [path, query = ''] = request.url().split('/api/')[1].split('?');
    const selectedPath = decodeURIComponent(query.split('&').find(part => part.startsWith('path='))?.slice(5) || '');
    const send = data => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(data) });
    if (path === 'migration/directories') {
      const current = selectedPath || '/home/user'; browsed.push(current);
      return send({ path: current, parent: current.startsWith('C:') ? 'C:\\Users\\测试用户' : '/home', roots: [{ name: '用户目录', path: '/home/user' }, { name: 'C:\\', path: windows }], items: current === '/home/user' ? [{ name: '.cloudflared', path: linux }, { name: '很长的中文目录名用于检查手机布局不会横向溢出', path: '/fixture/long' }] : [], truncated: false });
    }
    if (path === 'migration/preview') return send({ directory: selectedPath, certificatePresent: true, certificateValid: true, items: [item] });
    if (request.method() !== 'GET') {
      writes.push(path);
      if (path === 'migration/upload') { uploads++; return send({ uploadId, preview: { directory: '/private/uploads/fixture', certificatePresent: true, certificateValid: true, items: [item] } }); }
      if (path === `migration/upload/${uploadId}`) return send({ ok: true });
      if (path === 'migration/upload/import') {
        const body = request.postDataJSON();
        check(body.uploadId === uploadId && body.id === id && body.confirmLegacyStopped === true && !body.path, 'Folder import used a client-supplied backend path or omitted confirmation');
        tasks = [{ taskId: '444444444444444444444444', kind: 'tunnel.migrate', targetId: id, phase: 'saving_tunnel_credentials', state: 'succeeded', canCancel: false, startedAt: checkedAt }];
        return send(tasks[0]);
      }
      throw new Error(`Unexpected write: ${path}`);
    }
    if (path === 'auth/state') return send({ setupRequired: false });
    if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
    if (path === 'status') return send({ version: 'v0.2.0', port: 19119, dataDir: '/fixture', startedAt: checkedAt });
    if (path === 'config') return send({ schemaVersion: 1, revision: 1, server: { port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: {}, update: { channel: 'auto' } });
    if (path === 'cloudflared/status') return send({ installed: true, usable: true, platform: 'linux/amd64', binaryMode: 'managed' });
    if (path === 'cloudflare/status') return send({ state: 'authorized', certificatePresent: true, checkedAt, stale: false });
    if (path === 'tunnels') return send({ items: tasks.length ? [{ id, name: 'fixture', ownership: 'managed', localRuntimeState: 'stopped', remoteState: 'disconnected' }] : [], checkedAt, stale: false });
    if (path === 'tasks') return send({ items: tasks });
    if (path === 'update/sources') return send({ items: [] });
    throw new Error(`Unexpected API: ${path}`);
  });
  try {
    await view.goto(`${baseURL}/migration`);
    await view.getByRole('button', { name: '选择后端目录', exact: true }).click();
    await view.getByRole('button', { name: '.cloudflared', exact: true }).click();
    await view.getByRole('button', { name: '选择此目录', exact: true }).click();
    await view.getByText('site.yml', { exact: true }).waitFor();
    check(await view.getByRole('textbox', { name: '后端绝对路径', exact: true }).inputValue() === linux, 'Backend directory picker did not set the real server path');
    await view.getByRole('button', { name: '选择后端目录', exact: true }).click();
    await view.getByRole('combobox', { name: '快捷目录', exact: true }).selectOption(windows);
    await view.getByText(windows, { exact: true }).waitFor();
    await view.getByRole('button', { name: '选择此目录', exact: true }).click();
    check(await view.getByRole('textbox', { name: '后端绝对路径', exact: true }).inputValue() === windows, 'Windows path was mangled');
    await view.getByRole('tab', { name: '上传文件夹', exact: true }).click();
    await view.locator('input[webkitdirectory]').setInputFiles(folderPath);
    await view.getByText('site.yml', { exact: true }).waitFor();
    check(await view.getByRole('button', { name: '导入并接管', exact: true }).isDisabled(), 'Folder import omitted stop confirmation');
    await view.getByRole('checkbox').check();
    await view.getByRole('button', { name: '导入并接管', exact: true }).click();
    await view.getByText('已完成', { exact: true }).waitFor();
    await view.getByText('已接管', { exact: true }).waitFor();
    await view.getByRole('status').getByText('目录导入成功', { exact: true }).waitFor();
    check(uploads === 1 && !writes.includes('migration/import'), 'Folder chooser used backend path migration');
    const dimensions = [];
    for (const width of [390, 1440]) {
      await view.setViewportSize({ width, height: 900 });
      await view.evaluate(() => window.scrollTo(0, 0));
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/migration-upload-${width}.png`, fullPage: true });
      await view.getByRole('tab', { name: '后端目录', exact: true }).click();
      await view.getByRole('button', { name: '选择后端目录', exact: true }).click();
      dimensions.push(await view.evaluate(() => ({ width: innerWidth, scroll: document.documentElement.scrollWidth })));
      if (screenshotDir) await view.screenshot({ path: `${screenshotDir}/directory-picker-${width}.png`, fullPage: true });
      await view.getByRole('button', { name: '关闭', exact: true }).click();
    }
    check(errors.length === 0 && dimensions.every(size => size.scroll <= size.width), `Errors or overflow: ${JSON.stringify({ errors, dimensions })}`);
    return { linuxDirectorySelected: true, windowsPathPreserved: true, folderUploaded: true, confirmationRequired: true, importUsedUploadId: true, browsed, writes, dimensions, errors };
  } finally { await context.close(); }
}
