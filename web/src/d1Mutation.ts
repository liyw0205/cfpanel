export type D1Execution = { taskId: string; purpose: 'write' | 'initialize' | 'migrate' | 'restore'; label: string; sha256: string; bytes: number; createdAt: string; finishedAt?: string; outcome?: 'complete' | 'error' | 'not_started' | 'unchecked'; queries?: number; rowsRead?: number; rowsWritten?: number }
export type D1MutationIntent = D1Execution & { stage: 'starting' | 'uploading' | 'ingesting' | 'polling'; bookmark?: string }
export type D1MutationPreview = { fingerprint: string; sha256: string; bytes: number; repeated: boolean }
export const d1Purposes = { write: '数据操作', initialize: '初始化', migrate: '迁移', restore: '导入恢复' }
export const d1Outcomes = { complete: '执行成功', error: '云端执行失败', not_started: '未提交执行', unchecked: '已接受未核验结果' }
