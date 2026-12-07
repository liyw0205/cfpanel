import type { Task } from './types.ts'

export type PanelUpdateState = { taskId?: string; id?: string; phase: string; version?: string; error?: string; startedAt?: string; changedAt?: string; finishedAt?: string; bytes?: number; total?: number; recoveryPending?: boolean }
export const activePanelUpdatePhases = ['downloading', 'verifying', 'restarting', 'rollback']

export function panelUpdateTasks(items: PanelUpdateState[]): Task[] {
  return items.filter(item => (item.id || item.taskId) && item.phase && item.phase !== 'idle').map(item => ({
    taskId: `panel-update:${item.id || item.taskId}`, kind: 'panel.update', targetId: item.version || 'CFPanel',
    phase: item.phase, state: activePanelUpdatePhases.includes(item.phase) || item.recoveryPending ? 'running' : item.phase,
    error: item.error, canCancel: false, canResume: false,
    startedAt: item.startedAt || item.changedAt || '', changedAt: item.changedAt, finishedAt: item.finishedAt,
    bytes: item.bytes || 0, total: item.total || 0, result: { ...item },
  }))
}
