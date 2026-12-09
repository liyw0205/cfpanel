import type { Queue, QueueConsumer, QueueConsumerConfiguration, QueueConsumerSettings, QueueConsumerTargets, QueueConsumersSnapshot } from './queueTypes'
import type { SourceBuildQueueConsumer } from './sourceBuildTypes'
export type QueueConsumerDraft = { type: 'worker' | 'http_pull'; script: string; deadLetterId: string; concurrency: string; maxConcurrency: number | string; settings: Record<string, number | string> }
export const consumerNumberFields: { key: keyof QueueConsumerSettings; label: string; min: number; max: number; type?: string }[]
export function queueConsumerDraft(consumer?: QueueConsumer, queues?: Queue[]): QueueConsumerDraft
export function queueConsumerConfiguration(draft: QueueConsumerDraft, targets: QueueConsumerTargets | undefined, queueId: string): QueueConsumerConfiguration
export function queueConsumerMessageRisk(configuration: QueueConsumerConfiguration, previous?: QueueConsumer): boolean
export function queueConsumerSourceConflict(source: SourceBuildQueueConsumer | undefined, workerName: string | undefined, snapshot: QueueConsumersSnapshot | undefined): string
export function queueConsumerSourceDraft(source: SourceBuildQueueConsumer | undefined, workerName: string | undefined, snapshot: QueueConsumersSnapshot | undefined, targets: QueueConsumerTargets | undefined): { draft: QueueConsumerDraft; consumer?: QueueConsumer }
