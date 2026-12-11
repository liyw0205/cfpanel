import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTaskFeedbackTracker, isQuietTask, taskCategory, taskNames } from '../src/taskFeedback.ts';

const task = (state, kind = 'cloudflare.refresh', taskId = 'fixture', extra = {}) => ({ taskId, kind, state, ...extra });

test('origin diagnostics are tunnel logs without repeated feedback', () => {
  assert.equal(taskCategory('tunnel.diagnose'), 'tunnel');
  assert.equal(taskNames['tunnel.diagnose'], '隧道连通诊断');
  for (const state of ['queued', 'running', 'succeeded', 'failed', 'cancelled']) {
    const item = task(state, 'tunnel.diagnose', `diagnose-${state}`);
    assert.equal(isQuietTask(item), true);
    assert.equal(createTaskFeedbackTracker().accept(item), undefined);
  }
});

test('configuration snapshots report once in application logs without implying deployment', () => {
  const kind = 'apps.worker.history.save', tracker = createTaskFeedbackTracker();
  assert.equal(taskCategory(kind), 'applications');
  assert.equal(taskNames[kind], '保存 Worker 组合快照');
  const saved = task('succeeded', kind, 'snapshot', { result: { snapshotId: 'snapshot', remoteChanged: false } });
  assert.deepEqual(tracker.accept(saved), { kind: 'status', message: '组合快照保存成功' });
  assert.equal(tracker.accept(saved), undefined);
  for (const state of ['failed', 'cancelled', 'interrupted']) {
    assert.doesNotMatch(createTaskFeedbackTracker().accept({ ...saved, state })?.message || '', /保存成功|部署成功/);
  }
});

test('compatible application discovery reports scope without claiming a complete modern index', () => {
  const result = { discoverySource: 'scripts', discoveryLimited: true, count: 1 };
  assert.equal(taskCategory('apps.refresh'), 'applications');
  const tracker = createTaskFeedbackTracker();
  const finished = task('succeeded', 'apps.refresh', 'compatible', { result });
  assert.match(tracker.accept(finished).message, /刷新成功.*兼容列表.*仅包含已部署脚本.*应用日志/);
  assert.equal(tracker.accept(finished), undefined);
  assert.equal(createTaskFeedbackTracker().accept({ ...finished, automatic: true }), undefined);
  assert.doesNotMatch(createTaskFeedbackTracker().accept({ ...finished, state: 'failed' }).message, /刷新成功/);
  assert.doesNotMatch(createTaskFeedbackTracker().accept({ ...finished, result: {} }).message, /兼容列表/);
});

test('queue lifecycle feedback separates verified writes, unknown results and local acceptance', () => {
  for (const kind of ['apps.queues.create', 'apps.queues.update', 'apps.queues.delete', 'apps.queues.resolve']) {
    assert.equal(taskCategory(kind), 'applications');
    const feedback = result => createTaskFeedbackTracker().accept(task('succeeded', kind, 'queue', { result }));
    assert.equal(feedback({ queueVerified: true }).kind, 'status');
    assert.match(feedback({ queueDeleted: true }).message, /删除并核验成功/);
    assert.match(feedback({ queueVerified: true, accepted: true }).message, /不授予删除归属/);
    assert.equal(feedback({ verifyRequired: true }).kind, 'alert');
    assert.match(feedback({ verifyRequired: true }).message, /不会重复提交.*应用日志/);
    assert.equal(feedback({ abandoned: true }).kind, 'alert');
    assert.match(feedback({ abandoned: true }).message, /不代表云端操作成功/);
  }
});

test('consumer feedback distinguishes verified association, removal, acceptance and unknown writes', () => {
  for (const kind of ['apps.queues.consumer.create', 'apps.queues.consumer.update', 'apps.queues.consumer.delete']) {
    assert.equal(taskCategory(kind), 'applications');
    assert.ok(taskNames[kind]);
    const feedback = result => createTaskFeedbackTracker().accept(task('succeeded', kind, 'consumer', { result }));
    assert.match(feedback({ consumerVerified: true }).message, /消费者.*核验成功/);
    assert.match(feedback({ consumerDeleted: true }).message, /解除并核验成功.*队列及消息保留/);
    assert.match(feedback({ consumerVerified: true, accepted: true }).message, /所选消费者.*未重复创建/);
    assert.equal(feedback({ verifyRequired: true }).kind, 'alert');
    assert.match(feedback({ abandoned: true }).message, /不代表云端操作成功/);
  }
});

test('preserved live exports update notices belong in application logs and toasts', () => {
  assert.equal(taskCategory('apps.worker.update'), 'applications');
  const feedback = result => createTaskFeedbackTracker().accept(task('succeeded', 'apps.worker.update', 'live', { result }));
  const warning = feedback({ liveExportsPreserved: true, exportsReconciliation: { warnings: [{}], info: [] } });
  assert.equal(warning.kind, 'alert');
  assert.match(warning.message, /更新并核验成功.*警告.*应用日志/);
  const info = feedback({ exportsReconciliation: { warnings: [], info: [{}] } });
  assert.equal(info.kind, 'status');
  assert.match(info.message, /补充信息.*应用日志/);
  assert.doesNotMatch(feedback({ exportsReconciliation: { warnings: [], info: [] } }).message, /警告|补充信息/);
  const unknown = createTaskFeedbackTracker().accept(task('partial', 'apps.worker.update', 'unknown', { result: { verifyRequired: true, exportsReconciliation: { warnings: [{}] } } }));
  assert.match(unknown.message, /尚未核验/);
  assert.doesNotMatch(unknown.message, /核验成功/);
});

test('GitHub source imports remain application logs and never imply deployment', () => {
  assert.equal(taskCategory('apps.source.github'), 'applications');
  const result = createTaskFeedbackTracker().accept(task('succeeded', 'apps.source.github'));
  assert.equal(result.kind, 'status');
  assert.match(result.message, /导入成功.*固定 Commit.*尚未构建或部署/);
  for (const state of ['failed', 'cancelled', 'interrupted']) {
    const result = createTaskFeedbackTracker().accept(task(state, 'apps.source.github'));
    assert.doesNotMatch(result?.message || '', /导入成功/);
  }
});

test('resource creation distinguishes verified, unknown, accepted and abandoned results', () => {
  for (const kind of ['apps.resources.create', 'apps.resources.resolve']) {
    assert.equal(taskCategory(kind), 'applications');
    const feedback = result => createTaskFeedbackTracker().accept(task('succeeded', kind, 'resource', { result }));
    assert.match(feedback({ resourceVerified: true }).message, /尚未部署/);
    assert.match(feedback({ resourceVerified: true, accepted: true }).message, /未重复创建/);
    assert.equal(feedback({ verifyRequired: true }).kind, 'alert');
    assert.match(feedback({ abandoned: true }).message, /数据未修改/);
  }
});

test('automatic refreshes stay silent for every terminal state and event ordering', () => {
  for (const state of ['succeeded', 'failed', 'cancelled', 'interrupted']) {
    const tracker = createTaskFeedbackTracker();
    const automatic = task(state, 'cloudflare.refresh', state, { automatic: true });
    tracker.observe([{ ...automatic, state: 'running' }]);
    assert.deepEqual(tracker.observe([automatic]), []);
    assert.equal(tracker.accept(automatic), undefined);
    assert.equal(tracker.accept({ ...automatic, state: 'queued' }), undefined);
  }
});

test('ordinary DNS refreshes stay in logs without queued or terminal toast feedback', () => {
  for (const kind of ['cloudflare.zones.refresh', 'cloudflare.records.refresh']) {
    for (const state of ['succeeded', 'failed', 'partial', 'cancelled', 'interrupted']) {
      const tracker = createTaskFeedbackTracker();
      const finished = task(state, kind, `${kind}-${state}`, { automatic: false, error: 'Cloudflare rate limited the DNS API request' });
      assert.equal(isQuietTask(finished), true);
      assert.equal(taskCategory(kind), 'dns');
      tracker.observe([{ ...finished, state: 'running' }]);
      assert.deepEqual(tracker.observe([finished]), []);
      assert.equal(tracker.accept(finished), undefined);
      assert.equal(tracker.accept({ ...finished, state: 'queued' }), undefined);
    }
  }
  for (const kind of ['cloudflare.records.create', 'cloudflare.records.update', 'cloudflare.records.delete', 'cloudflare.dns-token.set']) {
    const finished = task('succeeded', kind);
    assert.equal(isQuietTask(finished), false);
    assert.ok(createTaskFeedbackTracker().accept(finished));
  }
});

test('refresh and DNS discovery are tunnel logs, not authorization logs', () => {
  for (const kind of ['cloudflare.refresh', 'cloudflare.dns', 'tunnel.credentials', 'tunnel.create.recover', 'tunnel.cleanup', 'tunnel.migrate']) assert.equal(taskCategory(kind), 'tunnel');
  for (const kind of ['cloudflare.login', 'cloudflare.import', 'cloudflare.clear']) assert.equal(taskCategory(kind), 'authorization');
  assert.equal(taskCategory('cloudflared.install'), 'binary');
  assert.equal(taskCategory('backup.restore'), 'backup');
  assert.equal(taskCategory('unknown.operation'), 'other');
});

test('Cloudflare API Token authorization is reported as an authorization task', () => {
  const kind = 'cloudflare.token.authorize';
  assert.equal(taskCategory(kind), 'authorization');
  assert.equal(taskNames[kind], 'Cloudflare API Token 授权');
  assert.match(createTaskFeedbackTracker().accept(task('succeeded', kind)).message, /API Token 验证并授权成功/);
});

test('DNS token and zone tasks have their own log category', () => {
  for (const kind of ['cloudflare.dns-token.set', 'cloudflare.dns-token.clear', 'cloudflare.zones.refresh', 'cloudflare.records.refresh', 'tunnel.dns.discover', 'tunnel.dns.bind', 'tunnel.dns.create']) assert.equal(taskCategory(kind), 'dns');
});

test('history is silent while an initially active task can complete', () => {
  const tracker = createTaskFeedbackTracker();
  assert.deepEqual(tracker.observe([task('succeeded'), task('failed', 'cloudflare.import', 'old')], false), []);
  assert.deepEqual(tracker.observe([task('succeeded'), task('running', 'cloudflare.import', 'live')]), []);
  assert.deepEqual(tracker.observe([task('succeeded'), task('succeeded', 'cloudflare.import', 'live')]), [{ kind: 'status', message: '授权证书导入成功' }]);
  assert.deepEqual(tracker.observe([task('succeeded', 'tunnel.start', 'older-new-history')]), []);
});

test('accepted activity finishes once across SSE, polling and repeated responses', () => {
  const tracker = createTaskFeedbackTracker();
  assert.equal(tracker.accept(task('queued')), undefined);
  assert.deepEqual(tracker.observe([task('succeeded')]), [{ kind: 'status', message: '刷新成功' }]);
  assert.deepEqual(tracker.observe([task('succeeded')]), []);
  assert.equal(tracker.accept(task('queued')), undefined);
  assert.equal(tracker.accept(task('succeeded')), undefined);
});

test('fast terminal responses and SSE-before-response are not lost', () => {
  const tracker = createTaskFeedbackTracker();
  assert.deepEqual(tracker.accept(task('succeeded')), { kind: 'status', message: '刷新成功' });
  assert.deepEqual(tracker.observe([task('succeeded', 'tunnel.credentials', 'fast')]), []);
  assert.deepEqual(tracker.accept(task('queued', 'tunnel.credentials', 'fast')), { kind: 'status', message: '隧道凭据导入成功' });
  assert.deepEqual(tracker.observe([task('succeeded', 'tunnel.credentials', 'fast')]), []);
});

test('named commands get success feedback while ordinary DNS refreshes remain quiet', () => {
  for (const kind of Object.keys(taskNames)) {
    const finished = task('succeeded', kind, 'fixture', { result: { deploymentVerified: true } });
    const result = createTaskFeedbackTracker().accept(finished);
    if (isQuietTask(finished)) { assert.equal(result, undefined); continue; }
    assert.equal(result.kind, 'status');
    assert.ok(result.message.includes('成功') || ['本机授权已清除', '备份已保存', '配置恢复完成'].includes(result.message));
  }
});

test('Pages operation acceptance is distinct from a verified remote deployment', () => {
  for (const action of ['trigger', 'retry', 'rollback']) {
    const kind = `apps.pages.operation.${action}`;
    assert.equal(taskCategory(kind), 'applications');
    const accepted = createTaskFeedbackTracker().accept(task('succeeded', kind, 'submitted', { result: { deploymentSubmitted: true, deploymentVerified: false } }));
    assert.match(accepted.message, /已提交.*等待云端构建/);
    assert.doesNotMatch(accepted.message, /成功/);
    const verified = createTaskFeedbackTracker().accept(task('succeeded', kind, 'verified', { result: { deploymentVerified: true } }));
    assert.match(verified.message, /成功.*已核验/);
    const unknown = createTaskFeedbackTracker().accept(task('partial', kind, 'unknown', { result: { verifyRequired: true } }));
    assert.match(unknown.message, /不要重复提交/);
  }
});

test('Pages deletion reports verified success or unresolved status once in application logs', () => {
  for (const kind of ['apps.pages.delete', 'apps.pages.deletion.refresh', 'apps.pages.deletion.acknowledge']) assert.equal(taskCategory(kind), 'applications');
  const tracker = createTaskFeedbackTracker();
  const unknown = task('partial', 'apps.pages.delete', 'delete', { result: { verifyRequired: true } });
  assert.match(tracker.accept(unknown).message, /不要重复提交/);
  assert.equal(tracker.accept(unknown), undefined);
  assert.match(createTaskFeedbackTracker().accept(task('succeeded', 'apps.pages.delete')).message, /KV\/D1\/R2 数据保留/);
  assert.equal(createTaskFeedbackTracker().accept(task('succeeded', 'apps.pages.deletion.refresh', 'auto', { automatic: true })), undefined);
});

test('Worker deletion feedback preserves snapshots and distinguishes unresolved associations', () => {
  const partial = createTaskFeedbackTracker().accept(task('partial', 'apps.worker.delete', 'partial', { result: { verifyRequired: true, snapshotId: 'snapshot' } }));
  assert.equal(partial.kind, 'alert');
  assert.match(partial.message, /快照已保存.*只读刷新.*确认继续/);
  assert.doesNotMatch(partial.message, /成功/);
  assert.equal(taskCategory('apps.worker.deletion.continue'), 'applications');
  const continued = createTaskFeedbackTracker().accept(task('succeeded', 'apps.worker.deletion.continue'));
  assert.match(continued.message, /成功.*快照.*保留/);
  const abandoned = createTaskFeedbackTracker().accept(task('succeeded', 'apps.worker.deletion.acknowledge', 'accepted', { result: { deleted: true, associationsUnverified: true } }));
  assert.equal(abandoned.kind, 'alert');
  assert.match(abandoned.message, /未核验.*另行处理/);
  assert.doesNotMatch(abandoned.message, /成功/);
});

test('failed, partial, interrupted and cancelled are never reported as success', () => {
  for (const [state, text, kind] of [['failed', '失败', 'alert'], ['partial', '部分完成', 'alert'], ['interrupted', '已中断', 'alert'], ['cancelled', '已取消', 'status']]) {
    const result = createTaskFeedbackTracker().accept(task(state, 'tunnel.create', state, { error: 'context deadline exceeded' }));
    assert.equal(result.kind, kind);
    assert.ok(result.message.includes(text));
    assert.ok(!result.message.includes('成功'));
  }
});

test('uncertain application writes warn against replay and direct the user to verification', () => {
  const result = createTaskFeedbackTracker().accept(task('partial', 'apps.worker.create', 'uncertain', { result: { verifyRequired: true } }));
  assert.equal(result.kind, 'alert');
  assert.match(result.message, /远端结果尚未核验/);
  assert.match(result.message, /不要重复提交/);
});

test('Pages domain registration is distinct from DNS and certificate activation', () => {
  for (const kind of ['apps.pages.domains.attach', 'apps.pages.domains.retry']) {
    const result = createTaskFeedbackTracker().accept(task('succeeded', kind, kind, { result: { activationPending: true } }));
    assert.equal(result.kind, 'status');
    assert.match(result.message, /仍待 DNS 或证书验证/);
    assert.doesNotMatch(result.message, /已生效/);
    assert.equal(taskCategory(kind), 'applications');
  }
});

test('Pages DNS feedback distinguishes verified writes from unresolved results and local dismissal', () => {
  const prefix = 'apps.pages.domains.dns.';
  for (const action of ['preview', 'create', 'delete', 'verify', 'dismiss']) assert.equal(taskCategory(prefix + action), 'applications');
  const unresolved = createTaskFeedbackTracker().accept(task('succeeded', prefix + 'verify', 'unknown', { result: { needsReview: true, verified: false } }));
  assert.equal(unresolved.kind, 'alert');
  assert.match(unresolved.message, /仍需人工核验/);
  assert.doesNotMatch(unresolved.message, /成功/);
  assert.match(createTaskFeedbackTracker().accept(task('succeeded', prefix + 'dismiss')).message, /本地.*未重复写入/);
  assert.match(createTaskFeedbackTracker().accept(task('succeeded', prefix + 'delete')).message, /Pages 关联保留/);
  assert.match(createTaskFeedbackTracker().accept(task('succeeded', prefix + 'create')).message, /域名激活以 Cloudflare 状态为准/);
});

test('DNS warnings stay visible even when the tunnel refresh succeeds', () => {
  const result = createTaskFeedbackTracker().accept(task('succeeded', 'cloudflare.refresh', 'dns-warning', { result: { dnsError: 'DNS query timed out or could not reach Cloudflare' } }));
  assert.equal(result.kind, 'alert');
  assert.match(result.message, /域名同步失败/);
  assert.doesNotMatch(result.message, /刷新成功/);
});

test('combined Pages DNS feedback distinguishes partial completion and selected deletion', () => {
  for (const action of ['preview', 'continue', 'verify']) assert.equal(taskCategory(`apps.pages.domains.lifecycle.${action}`), 'applications');
  const partial = createTaskFeedbackTracker().accept(task('partial', 'apps.pages.domains.attach', 'partial', { result: { verifyRequired: true, pagesVerified: true } }));
  assert.equal(partial.kind, 'alert'); assert.match(partial.message, /Pages.*已完成.*DNS 尚未完成/); assert.doesNotMatch(partial.message, /成功/);
  for (const [operation, text] of [['create', '已创建'], ['keep', '保留'], ['delete', '已删除']]) {
    const success = createTaskFeedbackTracker().accept(task('succeeded', 'apps.pages.domains.detach', operation, { result: { dnsVerified: true, dnsOperation: operation } }));
    assert.match(success.message, new RegExp(text));
    if (operation === 'delete') assert.doesNotMatch(success.message, /保留/);
  }
});

test('new attempts notify independently and reset forgets the old session', () => {
  const tracker = createTaskFeedbackTracker();
  assert.ok(tracker.accept(task('succeeded')));
  assert.ok(tracker.accept(task('succeeded', 'cloudflare.refresh', 'retry')));
  tracker.reset();
  assert.deepEqual(tracker.observe([task('succeeded')], false), []);
  assert.ok(tracker.accept(task('succeeded')));
});
