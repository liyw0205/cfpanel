export type QueueConsumer = {
  consumer_id: string
  type: string
  script_name?: string
  queue_name?: string
  dead_letter_queue?: string
  created_on?: string
  fingerprint: string
  editable: boolean
  settings: QueueConsumerSettings
}
export type QueueConsumerSettings = { batch_size?: number; max_concurrency?: number | null; max_retries?: number; max_wait_time_ms?: number; retry_delay?: number; visibility_timeout_ms?: number }
export type QueueConsumerConfiguration = { type: 'worker' | 'http_pull'; script_name?: string; dead_letter_queue?: string; settings: QueueConsumerSettings }
export type QueueConsumersSnapshot = { queue: Queue; items: QueueConsumer[]; checkedAt: string }
export type QueueConsumerTargets = { workers: { name: string }[]; queues: Queue[] }

export type Queue = {
  queue_id: string
  queue_name: string
  jurisdiction?: string
  created_on?: string
  modified_on?: string
  fingerprint?: string
  settingsEditable?: boolean
  settings: { delivery_delay?: number; delivery_paused?: boolean; message_retention_period?: number }
  producers: { type: string; script?: string; bucket_name?: string }[] | null
  producers_total_count?: number
  consumers: QueueConsumer[] | null
  consumers_total_count?: number
}

export type QueuesSnapshot = { items: Queue[]; checkedAt: string }
export type QueueSettings = Queue['settings']
export type QueueOperation = { taskId: string; provider: string; action: string; queueId?: string; name: string; status: string; startedAt: string; settings: QueueSettings; consumer?: { consumerId?: string; configuration?: QueueConsumerConfiguration } }
export type QueueOperationFile = { items: QueueOperation[]; owned: { queueId: string; name: string; createdOn: string }[] }
export type QueueDeletePreview = { queue: Queue; fingerprint: string; scanComplete: boolean; references: { provider: string; application: string; binding: string; versionId?: string }[]; blockers: string[] }
