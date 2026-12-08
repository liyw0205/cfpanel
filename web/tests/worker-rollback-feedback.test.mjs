import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createTaskFeedbackTracker, taskCategory } from '../src/taskFeedback.ts';

test('Worker rollback distinguishes success, unknown outcome and explicit secret confirmation', () => {
  const task = (state, result) => ({ taskId: 'rollback', kind: 'apps.worker.deployments.rollback', state, result });
  assert.equal(taskCategory('apps.worker.deployments.rollback'), 'applications');
  assert.match(createTaskFeedbackTracker().accept(task('succeeded', { deploymentVerified: true })).message, /回滚并核验成功/);
  assert.match(createTaskFeedbackTracker().accept(task('partial', { verifyRequired: true })).message, /不要重复提交/);
  const refused = createTaskFeedbackTracker().accept(task('failed', { requiresSecretsConfirmation: true }));
  assert.equal(refused.kind, 'alert');
  assert.match(refused.message, /未自动强制回滚/);
});
