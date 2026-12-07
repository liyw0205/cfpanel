export default async function dnsWrite(page, { baseURL = 'http://127.0.0.1:19159', screenshotDir = 'build/dns-write-ui' } = {}) {
  const context = await page.context().browser().newContext({ viewport: { width: 1440, height: 960 } });
  const view = await context.newPage(), errors = [], requests = [];
  view.setDefaultTimeout(5000);
  const now = new Date().toISOString(), zoneId = 'b'.repeat(32), otherId = 'd'.repeat(32), recordId = 'c'.repeat(32);
  const authorization = { state: 'authorized', certificatePresent: true, checkedAt: now, stale: false };
  const accounts = [{ id: 'legacy', name: 'Fixture A', accountId: 'a'.repeat(32) }, { id: otherId, name: 'Fixture B', accountId: 'e'.repeat(32) }].map(item => ({ ...item, ...authorization, revision: 1, dnsToken: { configured: true, state: 'verified', revision: 1, checkedAt: now, writeState: 'unknown' } }));
  let records = [
    { id: recordId, name: 'www.example.com', type: 'A', content: '203.0.113.10', ttl: 300, proxied: false, fingerprint: 'f'.repeat(64) },
    { id: 'a'.repeat(32), name: 'example.com', type: 'NS', content: 'ns1.example.net', ttl: 86400, proxied: false, readOnly: true, readOnlyReason: 'zone_apex_nameserver_managed_by_cloudflare', fingerprint: 'a'.repeat(64) },
    { id: 'b'.repeat(32), name: 'future.example.com', type: 'TYPE99', content: 'future payload', data: { future: 'value' }, ttl: 300, proxied: false, readOnly: true, readOnlyReason: 'unsupported_record_type', fingerprint: 'b'.repeat(64) },
  ], pending = [], tasks = [], sequence = 0, uncertain = false;
  const check = (ok, message) => { if (!ok) throw new Error(message); };
  const makeTask = (kind, result, state = 'succeeded') => ({ taskId: (++sequence).toString(16).padStart(24, '0'), kind, result, targetId: 'account:legacy', state, phase: 'complete', startedAt: now, finishedAt: now, canCancel: false, bytes: 0, total: 0 });
  view.on('pageerror', error => errors.push(error.message));
  await view.addInitScript(() => { window.__dnsStreams = []; window.EventSource = class extends EventTarget { constructor() { super(); window.__dnsStreams.push(this); } close() {} }; });
  await view.route('**/api/**', async route => {
    const request = route.request(), path = request.url().split('/api/')[1].split('?')[0], method = request.method();
    const send = (data, status = 200) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(data) });
    if (method === 'GET') {
      if (path === 'auth/state') return send({ setupRequired: false });
      if (path === 'auth/session') return send({ csrf: 'fixture-csrf' });
      if (path === 'status') return send({ version: 'v0.8.0', port: 19119, startedAt: now });
      if (path === 'config') return send({ schemaVersion: 2, revision: 1, server: { bind: '0.0.0.0', port: 19119 }, cloudflared: { binaryMode: 'managed' }, runtime: { mode: 'process' }, tunnelDefaults: { originUrl: 'http://localhost:80', protocol: 'auto' }, update: { channel: 'auto' } });
      if (path === 'cloudflared/status') return send({ installed: true, usable: true, platform: 'linux/amd64', currentVersion: '2026.12.0' });
      if (path === 'update/sources') return send({ items: [] });
      if (path === 'panel-update') return send({ current: 'v0.8.0', latest: 'v0.8.0', available: false, installable: false, checkedAt: now, stale: false });
      if (path === 'cloudflare/status') return send(authorization);
      if (path === 'tunnels') return send({ items: [], checkedAt: now, stale: false });
      if (path === 'tasks') return send({ items: tasks });
      if (path === 'cloudflare/accounts') return send({ items: accounts });
      if (/cloudflare\/accounts\/[^/]+\/zones$/.test(path)) {
        const other = path.includes(otherId);
        return send({ items: [{ id: other ? '9'.repeat(32) : zoneId, name: other ? 'other.example.net' : 'example.com', status: 'active', accountId: other ? 'e'.repeat(32) : 'a'.repeat(32) }], page: 1, totalPages: 1, totalCount: 1, checkedAt: now, stale: false });
      }
      if (path.endsWith('/records/pending')) return send({ items: path.includes(otherId) ? [] : pending });
      if (path.endsWith('/records')) {
        const other = path.includes(otherId), items = other ? [] : records;
        return send({ items, zoneId: other ? '9'.repeat(32) : zoneId, zoneName: other ? 'other.example.net' : 'example.com', accountId: other ? 'e'.repeat(32) : 'a'.repeat(32), page: 1, totalPages: 1, totalCount: items.length, checkedAt: now, stale: false });
      }
      throw new Error(`Unexpected read: ${path}`);
    }
    requests.push({ method, path, body: request.postDataJSON(), key: request.headers()['idempotency-key'] });
    check(path.startsWith(`cloudflare/accounts/legacy/zones/${zoneId}/records`), `Unexpected write: ${method} ${path}`);
    const body = request.postDataJSON();
    let task;
    if (path.endsWith('/verify')) {
      pending = [];
      task = makeTask('cloudflare.records.verify', { zoneId, verified: true, needsReview: false, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else if (method === 'POST' && path.endsWith('/records')) {
      check(!!request.headers()['idempotency-key'], 'DNS create has no idempotency key');
      const input = body.input;
      if (input.type === 'TXT') check(input.content === 'fixture text', 'TXT content was changed by the form');
      if (input.type === 'CAA') check(JSON.stringify(input.data) === JSON.stringify({ flags: 128, tag: 'issuewild', value: '' }) && input.content === undefined, 'CAA data was not sent as structured fields');
      if (input.type === 'SRV') check(JSON.stringify(input.data) === JSON.stringify({ priority: 10, weight: 5, port: 5060, target: 'sip.example.net' }) && input.content === undefined, 'SRV data was not sent as structured fields');
      if (input.type === 'NS') check(input.content === 'ns1.example.net' && input.data === undefined, 'NS target was not sent as content');
      const names = { CAA: 'example.com', SRV: '_sip._tcp.example.com', NS: 'delegated.example.com', PTR: 'ptr.example.com', TLSA: '_443._tcp.example.com', SSHFP: 'ssh.example.com', DS: 'secure.example.com', DNSKEY: 'key.example.com', HTTPS: 'web.example.com', SVCB: '_xmpp._tcp.example.com', NAPTR: 'sip.example.com', URI: '_https._tcp.example.com' };
      records = [...records, { ...input, name: names[input.type] || 'test.example.com', id: String(records.length + 8).padStart(32, '0'), fingerprint: '7'.repeat(64) }];
      task = makeTask('cloudflare.records.create', { zoneId, verified: true, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else if (method === 'PATCH') {
      const edited = records.find(item => path.endsWith(`/${item.id}`));
      check(edited && body.expectedFingerprint === edited.fingerprint, 'Edit did not send the read fingerprint');
      records = records.map(item => item === edited ? { ...item, ...body.input } : item);
      if (uncertain && edited.id === recordId) {
        task = makeTask('cloudflare.records.update', { zoneId, needsReview: true }, 'partial');
        pending = [{ id: task.taskId, zoneId, recordId, name: 'www.example.com', type: 'A', operation: 'update', state: 'needs_review', createdAt: now }];
      } else task = makeTask('cloudflare.records.update', { zoneId, verified: true, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else if (method === 'DELETE') {
      check(body.confirm === true && !!body.expectedFingerprint, 'Delete did not request explicit confirmation/fingerprint');
      records = records.filter(item => !path.endsWith(`/${item.id}`));
      task = makeTask('cloudflare.records.delete', { zoneId, verified: true, cacheRefreshed: true, viewPage: 1, viewSearch: '', viewType: '' });
    } else throw new Error(`Unexpected write: ${method} ${path}`);
    tasks = [task, ...tasks];
    return send(task, 202);
  });
  try {
    await view.goto(`${baseURL}/dns`);
    await view.getByRole('button', { name: 'example.com', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.10', exact: true }).waitFor();
    const apexRow = view.getByRole('row').filter({ has: view.getByRole('cell', { name: 'example.com', exact: true }) });
    check(await apexRow.getByRole('button', { name: '删除记录', exact: true }).isDisabled(), 'Zone apex NS deletion was enabled');
    const futureRow = view.getByRole('row').filter({ has: view.getByRole('cell', { name: 'future.example.com', exact: true }) });
    check(await futureRow.getByText('只读', { exact: true }).count() === 1, 'Unknown DNS type is not shown read-only');
    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    let dialog = view.getByRole('dialog');
    await dialog.locator('form select').first().selectOption('TXT');
    await dialog.locator('form input').first().fill('test');
    await dialog.locator('form textarea').first().fill('fixture text');
    await dialog.getByRole('button', { name: '创建并核验', exact: true }).click();
    await view.getByRole('cell', { name: 'test.example.com', exact: true }).waitFor();
    check(await view.getByRole('dialog').count() === 0, 'Create dialog did not close');

    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    let structuredDialog = view.getByRole('dialog');
    await structuredDialog.getByLabel('记录类型').selectOption('CAA');
    await structuredDialog.getByLabel('名称').fill('@');
    await structuredDialog.getByLabel('Flags').fill('128');
    await structuredDialog.getByLabel('Tag').selectOption('issuewild');
    await structuredDialog.getByLabel('Value').fill('');
    await structuredDialog.getByRole('button', { name: '创建并核验', exact: true }).click();
    await view.getByRole('cell', { name: 'flags 128 · issuewild · 空值', exact: true }).waitFor();

    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    structuredDialog = view.getByRole('dialog');
    await structuredDialog.getByLabel('记录类型').selectOption('SRV');
    await structuredDialog.getByLabel('名称').fill('sip._tcp');
    await structuredDialog.getByLabel('Target').fill('sip.example.net');
    const beforeInvalid = requests.length;
    await structuredDialog.getByRole('button', { name: '创建并核验', exact: true }).click();
    await structuredDialog.getByText('SRV 名称须以 _service._proto 开头并位于当前区域内', { exact: true }).waitFor();
    check(requests.length === beforeInvalid, 'Invalid SRV name reached the API');
    await structuredDialog.getByLabel('名称').fill('_sip._tcp');
    await structuredDialog.getByLabel('Priority').fill('10');
    await structuredDialog.getByLabel('Weight').fill('5');
    await structuredDialog.getByLabel('Port').fill('5060');
    await structuredDialog.getByLabel('Target').fill('sip.example.net');
    await structuredDialog.getByRole('button', { name: '创建并核验', exact: true }).click();
    await view.getByRole('cell', { name: '10 · 5 · 5060 · sip.example.net', exact: true }).waitFor();

    const srvRow = view.getByRole('row').filter({ has: view.getByRole('cell', { name: '_sip._tcp.example.com', exact: true }) });
    await srvRow.getByRole('button', { name: '编辑记录', exact: true }).click();
    structuredDialog = view.getByRole('dialog');
    check(await structuredDialog.getByLabel('Port').inputValue() === '5060', 'SRV editor did not restore structured fields');
    await structuredDialog.getByLabel('Target').fill('.');
    await structuredDialog.getByRole('button', { name: '保存并核验', exact: true }).click();
    await view.getByRole('cell', { name: '10 · 5 · 5060 · .', exact: true }).waitFor();

    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    structuredDialog = view.getByRole('dialog');
    await structuredDialog.getByLabel('记录类型').selectOption('NS');
    await structuredDialog.getByLabel('名称').fill('delegated');
    await structuredDialog.getByLabel('Nameserver').fill('ns1.example.net');
    await structuredDialog.getByRole('button', { name: '创建并核验', exact: true }).click();
    await view.getByRole('row').filter({ has: view.getByRole('cell', { name: 'delegated.example.com', exact: true }) }).getByRole('cell', { name: 'ns1.example.net', exact: true }).waitFor();
    const nsRow = view.getByRole('row').filter({ has: view.getByRole('cell', { name: 'delegated.example.com', exact: true }) });
    await nsRow.getByRole('button', { name: '编辑记录', exact: true }).click();
    structuredDialog = view.getByRole('dialog');
    await structuredDialog.getByLabel('Nameserver').fill('ns2.example.net');
    check(await structuredDialog.getByRole('button', { name: '保存并核验', exact: true }).isDisabled(), 'NS edit did not require delegation confirmation');
    await structuredDialog.getByLabel('确认修改此子域的 NS 委派').check();
    await structuredDialog.getByRole('button', { name: '保存并核验', exact: true }).click();
    await nsRow.getByRole('cell', { name: 'ns2.example.net', exact: true }).waitFor();
    await nsRow.getByRole('button', { name: '删除记录', exact: true }).click();
    await view.getByRole('dialog').getByText('删除此 NS 将移除一个委派目标，可能中断该子域及其下级域名的解析。', { exact: true }).waitFor();
    await view.getByRole('dialog').getByRole('button', { name: '确认删除', exact: true }).click();
    await nsRow.waitFor({ state: 'detached' });

    const advancedCases = [
      { type: 'PTR', name: 'ptr', fields: [['目标域名', 'host.example.net']], input: { content: 'host.example.net' } },
      { type: 'TLSA', name: '_443._tcp', fields: [['Usage', '3'], ['Selector', '1'], ['Matching Type', '1'], ['证书或摘要（十六进制）', 'ab'.repeat(32)]], input: { data: { usage: 3, selector: 1, matching_type: 1, certificate: 'ab'.repeat(32) } } },
      { type: 'SSHFP', name: 'ssh', fields: [['Algorithm', '4'], ['指纹类型', '2'], ['Fingerprint（十六进制）', 'cd'.repeat(32)]], input: { data: { algorithm: 4, type: 2, fingerprint: 'cd'.repeat(32) } } },
      { type: 'DS', name: 'secure', fields: [['Key Tag', '12345'], ['Algorithm', '13'], ['Digest Type', '2'], ['Digest（十六进制）', 'ef'.repeat(32)]], input: { data: { key_tag: 12345, algorithm: 13, digest_type: 2, digest: 'ef'.repeat(32) } } },
      { type: 'DNSKEY', name: 'key', fields: [['Flags', '257'], ['Protocol', '3'], ['Algorithm', '15'], ['Public Key（Base64）', 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=']], input: { data: { flags: 257, protocol: 3, algorithm: 15, public_key: 'AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8=' } } },
      { type: 'HTTPS', name: 'web', fields: [['Priority', '1'], ['Target', '.'], ['服务参数', 'alpn="h2,h3" port="443"']], input: { data: { priority: 1, target: '.', value: 'alpn="h2,h3" port="443"' } } },
      { type: 'SVCB', name: '_xmpp._tcp', fields: [['Priority', '0'], ['Target', 'svc.example.net'], ['服务参数', '']], input: { data: { priority: 0, target: 'svc.example.net', value: '' } } },
      { type: 'NAPTR', name: 'sip', fields: [['Order', '100'], ['Preference', '10'], ['Flags', 's'], ['Service', 'SIP+D2U'], ['Regexp', ''], ['Replacement', '_sip._udp.example.net']], input: { data: { order: 100, preference: 10, flags: 's', service: 'SIP+D2U', regex: '', replacement: '_sip._udp.example.net' } } },
      { type: 'URI', name: '_https._tcp', fields: [['Weight', '20'], ['URI 目标', 'https://example.net/path'], ['优先级', '10']], input: { priority: 10, data: { weight: 20, target: 'https://example.net/path' } } },
    ];
    for (const item of advancedCases) {
      await view.getByRole('button', { name: '新增记录', exact: true }).click();
      let editor = view.getByRole('dialog');
      await editor.getByLabel('记录类型').selectOption(item.type);
      await editor.getByLabel('名称', { exact: true }).fill(item.name);
      for (const [label, value] of item.fields) {
        const control = editor.getByLabel(label);
        if (await control.evaluate(element => element.tagName) === 'SELECT') await control.selectOption(value);
        else await control.fill(value);
      }
      if (item.type === 'TLSA') {
        const before = requests.length;
        await editor.getByLabel('证书或摘要（十六进制）', { exact: true }).fill('ab');
        await editor.getByRole('button', { name: '创建并核验', exact: true }).click();
        await editor.getByText('证书须为十六进制，SHA256 摘要为 64 位，SHA512 为 128 位', { exact: true }).waitFor();
        check(requests.length === before, 'Invalid TLSA digest reached the API');
        await editor.getByLabel('证书或摘要（十六进制）', { exact: true }).fill('ab'.repeat(32));
      }
      await editor.getByRole('button', { name: '创建并核验', exact: true }).click();
      const advancedRow = view.getByRole('row').filter({ has: view.getByRole('cell', { name: `${item.name}.example.com`, exact: true }) });
      await advancedRow.waitFor();
      const createdInput = requests.at(-1).body.input;
      for (const [key, value] of Object.entries(item.input)) check(JSON.stringify(createdInput[key]) === JSON.stringify(value), `${item.type} wrong ${key}: ${JSON.stringify(createdInput)}`);
      check(createdInput.proxied === false, `${item.type} allowed proxying`);
      if (item.type !== 'PTR') check(createdInput.content === undefined, `${item.type} sent derived content`);
      await advancedRow.getByRole('button', { name: '编辑记录', exact: true }).click();
      editor = view.getByRole('dialog');
      for (const [label, value] of item.fields) check(await editor.getByLabel(label).inputValue() === value, `${item.type} failed to restore ${label}`);
      await editor.getByLabel('TTL').selectOption('600');
      await editor.getByRole('button', { name: '保存并核验', exact: true }).click();
      await advancedRow.getByRole('cell', { name: '600', exact: true }).waitFor();
      check(requests.at(-1).body.expectedFingerprint === '7'.repeat(64), `${item.type} update lost fingerprint`);
      await advancedRow.getByRole('button', { name: '删除记录', exact: true }).click();
      await view.getByRole('dialog').getByRole('button', { name: '确认删除', exact: true }).click();
      await advancedRow.waitFor({ state: 'detached' });
    }

    const row = view.getByRole('row').filter({ has: view.getByRole('cell', { name: 'www.example.com', exact: true }) });
    const editButton = row.getByRole('button', { name: '编辑记录', exact: true });
    const rowCount = await row.count();
    check(rowCount === 1, 'Existing DNS record row match count was ' + rowCount + ': ' + await view.locator('tbody').last().innerText());
    check(await editButton.count() === 1, 'Existing DNS record edit control is missing: ' + await row.innerText());
    check(await editButton.isEnabled(), 'Existing DNS record edit control is disabled: ' + await row.innerText());
    await editButton.click();
    dialog = view.getByRole('dialog');
    await dialog.locator('form input').nth(1).fill('203.0.113.11');
    await dialog.getByRole('button', { name: '保存并核验', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.11', exact: true }).waitFor();
    uncertain = true;
    const editAgain = row.getByRole('button', { name: '编辑记录', exact: true });
    check(await editAgain.count() === 1, 'DNS edit control disappeared after the first update: ' + await view.locator('tbody').last().innerText());
    check(await editAgain.isEnabled(), 'DNS edit control is disabled after the first update: ' + await view.locator('tbody').last().innerText());
    await editAgain.click();
    await view.getByRole('dialog').locator('form input').nth(1).fill('203.0.113.12');
    await view.getByRole('dialog').getByRole('button', { name: '保存并核验', exact: true }).click();
    await view.getByLabel('待核验 DNS 写入').waitFor();
    await view.getByRole('button', { name: '只读核验此操作', exact: true }).click();
    await view.getByRole('cell', { name: '203.0.113.12', exact: true }).waitFor();
    await view.getByLabel('待核验 DNS 写入').waitFor({ state: 'detached' });
    await view.getByRole('button', { name: '新增记录', exact: true }).click();
    await view.getByRole('combobox', { name: '选择 Cloudflare 账号', exact: true }).selectOption(otherId);
    await view.getByRole('button', { name: 'other.example.net', exact: true }).waitFor();
    check(await view.getByRole('dialog').count() === 0, 'Switching account retained a DNS draft dialog');
    check(await view.getByRole('cell', { name: 'www.example.com', exact: true }).count() === 0, 'Previous-account records remained visible');
    await view.getByRole('combobox', { name: '选择 Cloudflare 账号', exact: true }).selectOption('legacy');
    await view.getByRole('button', { name: 'example.com', exact: true }).click();
    await row.getByRole('button', { name: '删除记录', exact: true }).click();
    await view.getByRole('dialog').getByRole('button', { name: '确认删除', exact: true }).click();
    await view.getByRole('cell', { name: 'www.example.com', exact: true }).waitFor({ state: 'detached' });
    for (const width of [1440, 390]) {
      await view.setViewportSize({ width, height: 960 });
      await view.getByRole('button', { name: '新增记录', exact: true }).click();
      await view.getByRole('dialog').getByLabel('记录类型').selectOption('NAPTR');
      await view.getByRole('dialog').getByRole('button', { name: '创建并核验', exact: true }).scrollIntoViewIfNeeded();
      const dimensions = await view.evaluate(() => ({ width: innerWidth, body: document.documentElement.scrollWidth }));
      check(dimensions.body <= dimensions.width, `Horizontal overflow at ${width}`);
      await view.screenshot({ path: `${screenshotDir}/dns-create-${width}.png`, fullPage: true });
      await view.getByRole('dialog').getByRole('button', { name: '关闭', exact: true }).click();
    }
    check(errors.length === 0, `Browser errors: ${errors.join('; ')}`);
    return { requests: requests.map(({ method, path }) => ({ method, path })), screenshots: `${screenshotDir}/dns-create-{1440,390}.png`, errors };
  } finally { await context.close(); }
}
