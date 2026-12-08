export type AnalyticsRange = '1h' | '24h' | '7d'
export type AnalyticsPoint = { time: string; requests: number; errors: number }
export type WorkerAnalytics = {
  name: string; range: AnalyticsRange; start: string; end: string; bucketSeconds: number
  totals: { requests: number; errors: number; subrequests: number; cpuTimeP50Ms: number; cpuTimeP99Ms: number } | null
  series: AnalyticsPoint[]; statuses: { status: string; requests: number; errors: number }[]
  checkedAt: string; cached: boolean
}

export function analyticsBuckets(data: WorkerAnalytics): { time: string; point?: AnalyticsPoint }[] {
  const interval = data.bucketSeconds * 1000, end = Date.parse(data.end), start = Math.floor(Date.parse(data.start) / interval) * interval
  if (!Number.isFinite(interval) || interval <= 0 || !Number.isFinite(start) || !Number.isFinite(end) || end <= start || (end - start) / interval > 200) return []
  const values = new Map(data.series.map(point => [Date.parse(point.time), point]))
  const buckets: { time: string; point?: AnalyticsPoint }[] = []
  for (let time = start; time < end; time += interval) buckets.push({ time: new Date(time).toISOString(), point: values.get(time) })
  return buckets
}

export function invocationStatus(value: string) {
  const labels: Record<string, string> = { success: '执行成功', clientDisconnected: '客户端断开', scriptThrewException: '脚本异常', exceededResources: '超出资源限制', internalError: '运行时内部错误' }
  return labels[value] || value
}

export function analyticsNumber(value: number) { return value.toLocaleString(undefined, { maximumFractionDigits: 0 }) }
export function analyticsCPU(value: number) { return `${value.toLocaleString(undefined, { maximumFractionDigits: 3 })} ms` }
export function analyticsErrorRate(requests: number, errors: number) { return requests > 0 ? `${(errors / requests * 100).toLocaleString(undefined, { maximumFractionDigits: 2 })}%` : '无请求数据' }
