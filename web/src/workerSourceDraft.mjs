import { validateBundle } from './workerBundle.mjs'
import { workerServiceBuildDraft } from './workerServices.mjs'
import { workerQueueBuildDraft } from './workerQueues.mjs'
import { workerResourceBuildDraft } from './workerResourceSource.mjs'
import { sourceVariableBuildDraft, sourceVariableResult } from './sourceVariables.mjs'
import { workerDurableObjectBuildDraft } from './workerDurableObjectSource.mjs'

export function workerSourceDraft(result, includeServices, current, includeQueues = false, includeResources = false, includeVariables = false, includeDurableObjects = false) {
  if (!result.bundle) throw new Error('构建结果缺少 Worker 代码')
  const error = validateBundle(result.bundle)
  if (error) throw new Error(error)
  const currentDurableObjects = current.durableObjects || [], classes = current.classes || []
  const protectedBindings = [...current.bindings, ...currentDurableObjects, ...classes]
  const otherNames = [...protectedBindings, ...current.services, ...(current.queues || []), ...(current.resources || [])].map(binding => binding.name.trim()).filter(Boolean)
  const variables = includeVariables ? sourceVariableBuildDraft(current.variables || [], sourceVariableResult(result.receipt, result), [...otherNames, result.assets?.binding || current.assetsBinding || '']) : (current.variables || []).map(row => ({ ...row }))
  const reserved = [...current.bindings, ...classes, ...variables].map(binding => binding.name.trim()).filter(Boolean)
  const durableNames = currentDurableObjects.map(row => row.name.trim()).filter(Boolean)
  const assetBinding = result.assets ? result.assets.binding : current.assetsBinding
  if (assetBinding) reserved.push(assetBinding)
  const currentQueues = current.queues || []
  const currentResources = current.resources || [], resourceNames = currentResources.map(row => row.name.trim())
  const services = includeServices ? workerServiceBuildDraft(current.services, result.receipt.params.services || [], [...reserved, ...durableNames, ...resourceNames, ...currentQueues.map(row => row.name.trim())]) : current.services.map(row => ({ ...row }))
  const queues = includeQueues ? workerQueueBuildDraft(currentQueues, result.receipt.params.queues || [], [...reserved, ...durableNames, ...resourceNames, ...services.map(row => row.name.trim())]) : currentQueues.map(row => ({ ...row }))
  const resources = includeResources ? workerResourceBuildDraft(currentResources, result.receipt.params.resources || [], [...reserved, ...durableNames, ...services.map(row => row.name.trim()), ...queues.map(row => row.name.trim())]) : currentResources.map(row => ({ ...row }))
  const durableObjects = includeDurableObjects ? workerDurableObjectBuildDraft(currentDurableObjects, result.receipt.params.durableObjects || [], [...current.bindings, ...variables, ...services, ...queues, ...resources].map(row => row.name.trim()).concat(assetBinding || '').filter(Boolean), current.namespaces || [], current.workerName || '', classes) : currentDurableObjects.map(row => ({ ...row }))
  const allBindings = [...current.bindings, ...classes, ...variables, ...services, ...queues, ...resources, ...durableObjects]
  if (allBindings.length + (assetBinding ? 1 : 0) > 100) throw new Error('合并后的绑定超过 100 项')
  if (result.assets?.binding && allBindings.some(row => row.name.trim() === result.assets.binding)) throw new Error(`静态资源绑定 ${result.assets.binding} 与已有绑定冲突`)
  return { bundle: result.bundle, assets: result.assets, receipt: result.receipt, services, queues, resources, variables, durableObjects }
}
