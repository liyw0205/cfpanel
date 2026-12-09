import { validateBundle } from './workerBundle.mjs'
import { workerServiceBuildDraft } from './workerServices.mjs'
import { workerQueueBuildDraft } from './workerQueues.mjs'

export function workerSourceDraft(result, includeServices, current, includeQueues = false) {
  if (!result.bundle) throw new Error('构建结果缺少 Worker 代码')
  const error = validateBundle(result.bundle)
  if (error) throw new Error(error)
  const reserved = current.bindings.map(binding => binding.name.trim()).filter(Boolean)
  const assetBinding = result.assets ? result.assets.binding : current.assetsBinding
  if (assetBinding) reserved.push(assetBinding)
  const currentQueues = current.queues || []
  const services = includeServices ? workerServiceBuildDraft(current.services, result.receipt.params.services || [], [...reserved, ...currentQueues.map(row => row.name.trim())]) : current.services.map(row => ({ ...row }))
  const queues = includeQueues ? workerQueueBuildDraft(currentQueues, result.receipt.params.queues || [], [...reserved, ...services.map(row => row.name.trim())]) : currentQueues.map(row => ({ ...row }))
  if (result.assets?.binding && (current.bindings.some(binding => binding.name.trim() === result.assets.binding) || [...services, ...queues].some(row => row.name.trim() === result.assets.binding))) throw new Error(`静态资源绑定 ${result.assets.binding} 与已有绑定冲突`)
  return { bundle: result.bundle, assets: result.assets, receipt: result.receipt, services, queues }
}
