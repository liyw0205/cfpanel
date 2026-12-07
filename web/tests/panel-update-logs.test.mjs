import { test } from 'node:test';
import assert from 'node:assert/strict';
import { panelUpdateTasks } from '../src/panelUpdateLogs.ts';
import { taskCategory } from '../src/taskFeedback.ts';

test('panel history preserves original errors and JSON without task mutation actions', () => {
  const source = { id: 'fixture', phase: 'rolled_back', version: 'v0.9.0', error: 'health check timed out', startedAt: '2026-12-07T01:00:00Z', changedAt: '2026-12-07T01:01:00Z', finishedAt: '2026-12-07T01:01:00Z', bytes: 10, total: 10 };
  const [task] = panelUpdateTasks([source]);
  assert.equal(taskCategory(task.kind), 'panel');
  assert.equal(task.taskId, 'panel-update:fixture');
  assert.equal(task.state, 'rolled_back');
  assert.equal(task.error, source.error);
  assert.equal(task.targetId, source.version);
  assert.equal(task.canCancel, false);
  assert.equal(task.canResume, false);
  assert.deepEqual(task.result, source);
  assert.notEqual(task.result, source);
  assert.deepEqual(panelUpdateTasks([{ phase: 'idle' }, { id: 'unused', phase: '' }]), []);
});

test('panel progress and blocked recovery remain active, terminal history stays terminal', () => {
  for (const phase of ['downloading', 'verifying', 'restarting', 'rollback']) {
    assert.equal(panelUpdateTasks([{ id: 'fixture', phase }])[0].state, 'running');
  }
  for (const phase of ['succeeded', 'failed', 'interrupted', 'rolled_back']) {
    assert.equal(panelUpdateTasks([{ id: 'fixture', phase }])[0].state, phase);
  }
  assert.equal(panelUpdateTasks([{ id: 'fixture', phase: 'interrupted', recoveryPending: true }])[0].state, 'running');
});
