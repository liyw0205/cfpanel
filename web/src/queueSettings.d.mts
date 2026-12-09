import type { Queue, QueueSettings, QueueDeletePreview } from './queueTypes'
export type QueueSettingsDraft = { delay: number | string; retention: number | string; paused: string }
export function queueSettingsDraft(queue?: Queue): QueueSettingsDraft
export function queueSettingsPatch(queue: Queue | undefined, draft: QueueSettingsDraft): QueueSettings
export function queueRetentionRisk(queue: Queue | undefined, patch: QueueSettings): boolean
export function queueDeleteReady(preview?: QueueDeletePreview): boolean
