import { presentError } from './errors.ts'
import { partialTokenMessage } from './tokenFeedback.ts'
import type { Task } from './types.ts'

export const activeTaskStates = ['queued', 'running', 'waiting_user', 'cancelling']
export const taskCategories = { tunnel: '隧道', authorization: '授权', dns: 'DNS', applications: '应用', binary: 'cloudflared', panel: '面板更新', backup: '备份', other: '其他' }
export type TaskCategory = keyof typeof taskCategories
export function taskCategory(kind: string): TaskCategory {
  if (kind.startsWith('apps.')) return 'applications'
  if (kind.startsWith('cloudflare.dns-token.') || kind.startsWith('cloudflare.zones.') || kind.startsWith('cloudflare.records.') || kind.startsWith('tunnel.dns.')) return 'dns'
  if (kind.startsWith('tunnel.') || ['cloudflare.refresh', 'cloudflare.dns'].includes(kind)) return 'tunnel'
  if (kind.startsWith('cloudflare.')) return 'authorization'
  if (kind.startsWith('cloudflared.')) return 'binary'
  if (kind === 'panel.update') return 'panel'
  if (kind.startsWith('backup.')) return 'backup'
  return 'other'
}

export const taskNames: Record<string, string> = {
  'tunnel.local.configure': '保存隧道本机设置',
  'tunnel.history.save': '保存隧道快照', 'tunnel.history.rollback': '回滚隧道配置', 'tunnel.archive.preview': '预览隧道恢复', 'tunnel.archive.restore': '恢复隧道配置',
  'tunnel.token.import': '导入隧道运行 Token', 'tunnel.remote.refresh': '读取隧道云端配置', 'tunnel.remote.configure': '保存隧道云端配置', 'tunnel.remote.verify': '核验隧道云端配置',
  'tunnel.diagnose': '隧道连通诊断',
  'apps.resources.d1.export': '导出 D1 数据库',
  'apps.resources.r2.write': '上传 R2 对象', 'apps.resources.r2.delete': '删除 R2 对象', 'apps.resources.r2.import': '导入 R2 对象', 'apps.resources.r2.resolve': '核验 R2 对象',
  'apps.resources.d1.execute': '执行 D1 SQL', 'apps.resources.d1.resolve': '核验 D1 SQL 结果',
  'apps.resources.kv.write': '写入 KV 键值', 'apps.resources.kv.delete': '删除 KV 键', 'apps.resources.kv.import': '导入 KV 数据', 'apps.resources.kv.resolve': '核验 KV 数据变更',
  'apps.source.github': '导入 GitHub 源码',
  'apps.source.build': '源码独立构建',
  'apps.resources.create': '新建云端资源', 'apps.resources.resolve': '核验云端资源',
  'apps.queues.create': '新建队列', 'apps.queues.update': '更新队列配置', 'apps.queues.delete': '删除队列', 'apps.queues.resolve': '核验队列操作',
  'apps.queues.consumer.create': '创建队列消费者', 'apps.queues.consumer.update': '更新队列消费者', 'apps.queues.consumer.delete': '解除队列消费者',
  'apps.resources.register': '关联已有资源', 'apps.resources.preview': '扫描资源引用', 'apps.resources.delete': '删除云端资源', 'apps.resources.verify': '核验资源删除', 'apps.resources.forget': '解除资源记录',
  'cloudflare.api-token.set': '设置全局 API Token', 'cloudflare.api-token.clear': '清除全局 API Token',
  'apps.token.set': '设置独立 Token', 'apps.token.clear': '清除独立 Token', 'apps.account.bind': '绑定 API 账号', 'apps.refresh': '刷新应用列表',
  'apps.worker.create': '创建 Worker', 'apps.worker.refresh': '读取 Worker 配置', 'apps.worker.adopt': '接管 Worker',
  'apps.worker.forget': '解除 Worker 本机管理',
  'apps.worker.history.save': '保存 Worker 组合快照',
  'apps.worker.crons.refresh': '读取 Worker Cron', 'apps.worker.crons.configure': '保存 Worker Cron', 'apps.worker.crons.acknowledge': '接受 Worker Cron 状态',
  'apps.pages.create': '创建 Pages 项目', 'apps.pages.refresh': '刷新 Pages 状态', 'apps.pages.adopt': '接管 Pages 项目', 'apps.pages.forget': '解除 Pages 本机管理', 'apps.pages.deploy': '部署 Pages 产物',
  'apps.pages.domains.refresh': '刷新 Pages 域名', 'apps.pages.domains.attach': '添加 Pages 域名', 'apps.pages.domains.detach': '解除 Pages 域名', 'apps.pages.domains.retry': '重新验证 Pages 域名', 'apps.pages.domains.acknowledge': '确认 Pages 域名状态',
  'apps.pages.domains.dns.preview': '读取 Pages DNS 预览', 'apps.pages.domains.dns.create': '创建 Pages CNAME', 'apps.pages.domains.dns.delete': '删除所选 Pages CNAME', 'apps.pages.domains.dns.verify': '核验 Pages DNS 写入', 'apps.pages.domains.dns.dismiss': '解除 Pages DNS 核验锁',
  'apps.pages.domains.lifecycle.preview': '读取域名 DNS 联动预览', 'apps.pages.domains.lifecycle.continue': '继续 Pages DNS 联动', 'apps.pages.domains.lifecycle.verify': '只读核验 Pages DNS 联动',
  'apps.pages.config.save': '保存 Pages 环境配置', 'apps.pages.config.acknowledge': '确认 Pages 环境配置',
  'apps.pages.build.save': '保存 Pages 构建设置', 'apps.pages.build.acknowledge': '确认 Pages 构建设置', 'apps.pages.deployments.refresh': '刷新 Pages 部署记录', 'apps.pages.logs.refresh': '读取 Pages 构建日志',
  'apps.pages.operation.trigger': '部署 Git 分支', 'apps.pages.operation.retry': '重试 Pages 部署', 'apps.pages.operation.rollback': '回滚 Pages 生产部署',
  'apps.worker.delete': '删除远端 Worker', 'apps.worker.deletion.continue': '继续 Worker 删除', 'apps.worker.deletion.refresh': '核对 Worker 删除状态', 'apps.worker.deletion.acknowledge': '接受 Worker 删除状态',
  'apps.pages.delete': '删除远端 Pages', 'apps.pages.deletion.refresh': '核对 Pages 删除状态', 'apps.pages.deletion.acknowledge': '接受 Pages 删除状态',
  'apps.worker.update': '更新 Worker 代码与变量',
  'apps.worker.deployments.refresh': '刷新 Worker 云端部署', 'apps.worker.deployments.rollback': '回滚 Worker 版本', 'apps.worker.deployments.acknowledge': '接受 Worker 当前部署',
  'apps.worker.domains.refresh': '刷新 Worker 域名', 'apps.worker.zones.refresh': '刷新 Worker 区域',
  'apps.worker.domains.attach': '绑定 Worker 域名', 'apps.worker.domains.detach': '解除 Worker 域名', 'apps.worker.domains.acknowledge': '确认 Worker 域名状态',
  'apps.worker.routes.refresh': '刷新 Worker 路由', 'apps.worker.routes.create': '添加 Worker 路由', 'apps.worker.routes.update': '修改 Worker 路由', 'apps.worker.routes.delete': '删除 Worker 路由', 'apps.worker.routes.acknowledge': '确认 Worker 路由状态',
  'apps.worker.dev.refresh': '刷新 workers.dev 状态', 'apps.worker.dev.configure': '保存 workers.dev 设置', 'apps.worker.dev.acknowledge': '确认 workers.dev 状态',
  'panel.update': 'CFPanel 更新',
  'cloudflared.install': 'cloudflared 安装 / 更新', 'cloudflare.login': 'Cloudflare 浏览器授权', 'cloudflare.token.authorize': 'Cloudflare API Token 授权',
  'cloudflare.dns-token.set': '验证 DNS Token', 'cloudflare.dns-token.clear': '清除 DNS Token',
  'cloudflare.zones.refresh': '刷新可访问区域', 'cloudflare.records.refresh': '刷新 DNS 记录',
  'cloudflare.records.create': '创建 DNS 记录', 'cloudflare.records.update': '修改 DNS 记录', 'cloudflare.records.delete': '删除 DNS 记录',
  'cloudflare.records.verify': '核验 DNS 写入', 'cloudflare.records.dismiss': '解除 DNS 写入核验',
  'cloudflare.import': '导入授权证书', 'cloudflare.clear': '清除本机授权',
  'cloudflare.refresh': '刷新隧道', 'cloudflare.dns': '同步已有域名',
  'tunnel.create': '创建隧道', 'tunnel.create.recover': '恢复隧道创建', 'tunnel.configure': '保存隧道配置',
  'tunnel.ingress.validate': '验证 ingress', 'tunnel.ingress.import.preview': '预览 ingress 导入',
  'tunnel.start': '启动隧道', 'tunnel.stop': '停止隧道', 'tunnel.restart': '重启隧道',
  'tunnel.autostart': '更新自启策略', 'tunnel.credentials': '导入隧道凭据', 'tunnel.dns': '设置 DNS 路由',
  'tunnel.dns.discover': '扫描旧 CNAME', 'tunnel.dns.bind': '关联 DNS 记录', 'tunnel.dns.create': '创建隧道路由记录',
  'tunnel.delete': '删除隧道', 'tunnel.cleanup': '清理隧道本地残留', 'tunnel.migrate': '导入隧道配置',
  'backup.create': '创建配置备份', 'backup.upload': '导入配置备份', 'backup.restore': '恢复配置备份',
}
const successMessages: Record<string, string> = {
  'apps.worker.history.save': '组合快照保存成功',
  'apps.resources.d1.export': 'D1 导出文件生成成功，可在 D1 内容中下载 SQL 文件',
  'apps.resources.register': '已有资源关联成功，未自动绑定或部署', 'apps.resources.preview': '资源引用扫描成功', 'apps.resources.delete': '云端资源删除并核验成功', 'apps.resources.verify': '资源删除状态核验成功', 'apps.resources.forget': '本机资源记录解除成功，云端资源与数据保留',
  'apps.source.github': 'GitHub 源码导入成功，已固定 Commit，尚未构建或部署',
  'apps.source.build': '源码构建与产物校验成功，尚未部署',
  'cloudflare.api-token.set': '全局 Token 设置保存成功', 'cloudflare.api-token.clear': '全局 Token 清除成功，单独配置保留',
  'apps.token.set': '独立 Token 设置保存成功', 'apps.token.clear': '独立 Token 清除成功', 'apps.account.bind': '账号身份绑定成功', 'apps.refresh': '应用列表刷新成功',
  'apps.worker.create': 'Worker 创建并核验成功', 'apps.worker.refresh': 'Worker 配置读取成功', 'apps.worker.adopt': 'Worker 接管成功',
  'apps.worker.forget': '解除本机管理成功，远端 Worker 保留',
  'apps.worker.crons.configure': 'Cron 保存并核验成功，配置传播以 Cloudflare 状态为准', 'apps.worker.crons.acknowledge': '当前 Cron 状态接受成功，未重复修改',
  'apps.pages.create': 'Pages 项目创建成功', 'apps.pages.refresh': 'Pages 状态刷新成功', 'apps.pages.adopt': 'Pages 项目接管成功', 'apps.pages.forget': '解除本机管理成功，远端 Pages 保留', 'apps.pages.deploy': 'Pages 部署并核验成功',
  'apps.pages.domains.refresh': 'Pages 域名刷新成功', 'apps.pages.domains.attach': 'Pages 域名添加并核验成功', 'apps.pages.domains.detach': 'Pages 域名解除成功，DNS 记录保留', 'apps.pages.domains.retry': 'Pages 域名重新验证提交成功', 'apps.pages.domains.acknowledge': '当前 Pages 域名状态确认成功',
  'apps.pages.domains.dns.preview': 'Pages DNS 预览刷新成功', 'apps.pages.domains.dns.create': 'Pages CNAME 创建并核验成功，域名激活以 Cloudflare 状态为准', 'apps.pages.domains.dns.delete': '所选 CNAME 删除并核验成功，Pages 关联保留', 'apps.pages.domains.dns.verify': 'Pages DNS 写入核验成功', 'apps.pages.domains.dns.dismiss': '本地 DNS 核验锁解除成功，未重复写入',
  'apps.pages.config.save': 'Pages 配置保存并核验成功，新部署后生效', 'apps.pages.config.acknowledge': '当前 Pages 配置接受成功，未重复提交',
  'apps.pages.build.save': 'Pages 构建设置保存并核验成功，下次构建生效', 'apps.pages.build.acknowledge': '当前构建设置接受成功，未重复提交', 'apps.pages.deployments.refresh': 'Pages 部署记录刷新成功', 'apps.pages.logs.refresh': 'Pages 构建日志读取成功',
  'apps.worker.delete': 'Worker 删除并核验成功，快照与 KV/D1/R2 数据保留', 'apps.worker.deletion.continue': 'Worker 剩余删除步骤完成并核验成功，快照与数据资源保留', 'apps.worker.deletion.refresh': 'Worker 删除范围与状态读取成功', 'apps.worker.deletion.acknowledge': '当前状态接受成功，未重复删除',
  'apps.pages.delete': 'Pages 删除并核验成功，KV/D1/R2 数据保留', 'apps.pages.deletion.refresh': 'Pages 删除范围与状态读取成功', 'apps.pages.deletion.acknowledge': '当前 Pages 状态接受成功，未重复删除',
  'apps.worker.update': 'Worker 更新并核验成功',
  'apps.worker.deployments.refresh': 'Worker 云端部署读取成功', 'apps.worker.deployments.rollback': 'Worker 版本回滚并核验成功', 'apps.worker.deployments.acknowledge': '当前部署接受成功，未重复回滚',
  'apps.worker.domains.refresh': 'Worker 域名刷新成功', 'apps.worker.zones.refresh': '可用区域刷新成功',
  'apps.worker.domains.attach': '域名绑定并核验成功', 'apps.worker.domains.detach': '域名解除成功，关联证书可能仍保留', 'apps.worker.domains.acknowledge': '当前域名状态确认成功',
  'apps.worker.routes.refresh': '路由刷新成功', 'apps.worker.routes.create': '路由添加并核验成功', 'apps.worker.routes.update': '路由修改并核验成功', 'apps.worker.routes.delete': '路由删除并核验成功', 'apps.worker.routes.acknowledge': '当前路由状态确认成功',
  'apps.worker.dev.refresh': 'workers.dev 状态刷新成功', 'apps.worker.dev.configure': 'workers.dev 设置保存并核验成功', 'apps.worker.dev.acknowledge': '当前 workers.dev 状态确认成功',
  'cloudflare.refresh': '刷新成功', 'cloudflare.dns': '域名同步成功', 'cloudflare.login': 'Cloudflare 授权成功', 'cloudflare.token.authorize': 'Cloudflare API Token 验证并授权成功',
  'cloudflare.dns-token.set': 'DNS Token 设置保存成功', 'cloudflare.dns-token.clear': 'DNS Token 清除成功',
  'cloudflare.zones.refresh': '区域刷新成功', 'cloudflare.records.refresh': 'DNS 记录刷新成功',
  'cloudflare.records.create': 'DNS 记录创建并核验成功', 'cloudflare.records.update': 'DNS 记录修改并核验成功', 'cloudflare.records.delete': 'DNS 记录删除并核验成功',
  'cloudflare.records.verify': 'DNS 写入核验成功', 'cloudflare.records.dismiss': '本地 DNS 写入核验锁已成功解除',
  'cloudflare.import': '授权证书导入成功', 'cloudflare.clear': '本机授权已清除',
  'tunnel.credentials': '隧道凭据导入成功', 'tunnel.migrate': '隧道配置导入成功',
  'tunnel.ingress.validate': 'ingress 校验成功', 'tunnel.ingress.import.preview': 'ingress 导入预览成功', 'tunnel.configure': '隧道配置保存成功',
  'tunnel.dns.discover': '区域扫描成功', 'tunnel.dns.bind': 'DNS 记录关联成功', 'tunnel.dns.create': '隧道路由记录创建并核验成功',
  'backup.create': '备份已保存', 'backup.upload': '备份已保存', 'backup.restore': '配置恢复完成',
}
type TaskFeedback = { message: string; kind: 'status' | 'alert' }
export function isQuietTask(task: Task): boolean {
  return !!task.automatic || ['tunnel.diagnose', 'tunnel.remote.refresh', 'tunnel.archive.preview', 'cloudflare.zones.refresh', 'cloudflare.records.refresh', 'apps.worker.crons.refresh'].includes(task.kind)
}
function terminalFeedback(task: Task): TaskFeedback | undefined {
  const name = taskNames[task.kind] || '操作'
	if (task.kind.startsWith('tunnel.remote.')) {
		if (task.result?.acceptedCurrent === true) return { kind: 'status', message: '已保留云端现状；没有重复写入，不代表上次保存成功' }
		if (task.result?.verifyRequired === true) return { kind: 'alert', message: '云端配置结果待核验，请在隧道云端配置中核验；不会重复写入，详情见日志' }
	}
  if (task.kind.startsWith('apps.worker.crons.') && task.result?.verifyRequired === true) return { kind: 'alert', message: 'Cron 修改结果待核验，请在 Cron 中只读刷新或明确接受当前状态；未重复提交，详情见应用日志。' }
  if (task.kind === 'apps.refresh' && task.state === 'succeeded' && task.result?.discoveryLimited === true) return { kind: 'status', message: '应用刷新成功，已使用兼容列表；仅包含已部署脚本，详情见应用日志。' }
  if (task.kind.startsWith('apps.queues.')) {
    if (task.result?.abandoned === true) return { kind: 'alert', message: '已放弃本地队列核验，不代表云端操作成功；未重复提交或删除消息。' }
    if (task.result?.queueDeleted === true) return { kind: 'status', message: '队列删除并核验成功。' }
    if (task.result?.consumerDeleted === true) return { kind: 'status', message: '消费者解除并核验成功，Worker、队列及消息保留。' }
    if (task.result?.consumerVerified === true) return { kind: 'status', message: task.result.accepted ? '所选消费者已核验并接受，未重复创建。' : `${name}并核验成功。` }
    if (task.result?.queueVerified === true) return { kind: 'status', message: task.result.accepted ? '所选队列已核验并接受，未重复创建，不授予删除归属。' : `${name}并核验成功。` }
    if (task.result?.verifyRequired === true) return { kind: 'alert', message: '队列操作仍待核验，请在 Queues 中只读核验；不会重复提交，详情见应用日志。' }
  }
  if (task.kind.startsWith('apps.resources.r2.')) {
    if (task.result?.r2Verified === true) return { kind: 'status', message: `${name}成功，对象状态已核验。` }
    if (task.result?.acceptedUnchecked === true) return { kind: 'alert', message: 'R2 操作已结束，未提交部分已放弃；不代表变更成功，不撤销已完成操作。' }
    if (task.result?.canContinue === true) return { kind: 'status', message: '已提交的 R2 对象核验成功，可重新提供原文件并明确继续未提交部分。' }
    if (task.result?.verifyRequired === true) return { kind: 'alert', message: 'R2 操作尚未完成，请在 R2 内容中只读核验；不会重放已提交操作，详情见应用日志。' }
  }
  if (['apps.resources.d1.execute', 'apps.resources.d1.resolve'].includes(task.kind)) {
    if (task.result?.d1Outcome === 'complete') return { kind: 'status', message: 'D1 SQL 执行成功，结果已核验。' }
    if (task.result?.d1Outcome === 'unchecked') return { kind: 'alert', message: '已接受未核验的 D1 结果，仅解除本地操作锁，不代表执行成功。' }
    if (task.result?.d1Outcome === 'not_started') return { kind: 'alert', message: 'D1 SQL 未提交执行，操作已结束；详情见应用日志。' }
    if (task.result?.verifyRequired === true) return { kind: 'alert', message: 'D1 SQL 结果仍待核验，请在 D1 内容中继续查询；不会重新执行，详情见应用日志。' }
  }
  if (task.kind.startsWith('apps.resources.kv.')) {
    if (task.result?.kvVerified === true) return { kind: 'status', message: `${name}成功，当前键状态已核验。` }
    if (task.result?.acceptedUnchecked === true) return { kind: 'alert', message: '已接受未核验的 KV 结果，仅解除本地操作锁；未重复写入，不表示变更成功。' }
    if (task.result?.verifyRequired === true) return { kind: 'alert', message: 'KV 数据变更结果仍待核验，请在 KV 内容中只读核验；不会重复写入，详情见应用日志。' }
  }
  if (task.kind.startsWith('apps.resources.')) {
    if (task.result?.resourceDeleted === true) return { kind: 'status', message: '云端资源删除并核验成功。' }
    if (task.result?.acceptedPresent === true) return { kind: 'status', message: '资源仍存在的状态接受成功，未重复删除；再次删除需重新预览。' }
    if (['apps.resources.delete', 'apps.resources.verify'].includes(task.kind) && task.result?.verifyRequired === true) return { kind: 'alert', message: '资源删除结果仍待核验，请在资源管理中只读核验；不会重复删除，详情见应用日志。' }
    if (task.kind === 'apps.resources.preview' && task.state === 'succeeded' && (task.result?.preview as { blockers?: unknown[] } | undefined)?.blockers?.length) return { kind: 'alert', message: '资源引用预览完成，当前不满足删除条件。' }
    if (task.result?.abandoned === true) return { kind: 'status', message: '本地核验已放弃，云端资源和数据未修改。' }
    if (task.result?.resourceVerified === true) return { kind: 'status', message: task.result.accepted ? '所选资源已核验并接受，未重复创建。' : '资源创建并核验成功，尚未部署应用。' }
    if (task.result?.verifyRequired === true) return { kind: 'alert', message: '资源新建结果仍待核验，请在新建资源浮窗查看；未重复创建，详情见应用日志。' }
  }
  if (task.result?.requiresSecretsConfirmation === true) return { kind: 'alert', message: '普通回滚已被拒绝，Secret 与目标版本不兼容。请在云端部署中核对后再次确认，未自动强制回滚。' }
  if (task.result?.associationsUnverified === true) return { kind: 'alert', message: '已接受 Worker 不存在的状态，未核验的关联需另行处理；未重复删除，详情见应用日志。' }
  if (task.result?.verifyRequired === true && task.result?.snapshotId && task.kind.startsWith('apps.worker.delet')) return { kind: 'alert', message: 'Worker 删除流程尚未完成，删除前快照已保存；请在删除页只读刷新或确认继续，详情见应用日志。' }
  if (task.result?.verifyRequired === true && task.result?.pagesVerified === true) return { kind: 'alert', message: 'Pages 域名操作已完成，DNS 尚未完成；请在域名页核验或明确继续，详情见应用日志。' }
  if (task.result?.verifyRequired === true) return { kind: 'alert', message: `${name}已提交，但远端结果尚未核验，请刷新应用并查看日志；不要重复提交。` }
  if (task.state === 'succeeded') {
    const reconciliation = task.result?.exportsReconciliation as { warnings?: unknown[]; info?: unknown[] } | undefined
    if (task.kind === 'apps.worker.create' && reconciliation?.warnings?.length) return { kind: 'alert', message: 'Worker 与 SQLite DO 类创建并核验成功，Cloudflare 返回警告，请查看应用日志。' }
    if (task.kind === 'apps.worker.create' && reconciliation?.info?.length) return { kind: 'status', message: 'Worker 与 SQLite DO 类创建并核验成功，Cloudflare 返回补充信息，详情见应用日志。' }
    if (task.kind === 'apps.worker.update' && reconciliation?.warnings?.length) return { kind: 'alert', message: 'Worker 更新并核验成功，已有导出声明保持不变；Cloudflare 返回警告，请查看应用日志。' }
    if (task.kind === 'apps.worker.update' && reconciliation?.info?.length) return { kind: 'status', message: 'Worker 更新并核验成功，Cloudflare 返回补充信息，详情见应用日志。' }
    const tokenMessage = partialTokenMessage(task)
    if (tokenMessage) return { kind: 'status', message: tokenMessage }
    if (task.result?.dnsVerified === true && task.result?.dnsOperation) return { kind: task.result.cacheRefreshed === false ? 'alert' : 'status', message: `Pages 域名 DNS 联动成功，${task.result.dnsOperation === 'delete' ? '所选 CNAME 已删除' : task.result.dnsOperation === 'keep' ? '已有 CNAME 保留' : 'CNAME 已创建'}${task.result?.activationPending ? '，域名仍待 DNS 或证书验证' : ''}${task.result.cacheRefreshed === false ? '，列表尚未刷新，请刷新域名' : ''}。` }
    if (task.kind.startsWith('apps.pages.operation.')) return task.result?.deploymentVerified === true
      ? { kind: 'status', message: `${name}成功，远端部署已核验。` }
      : { kind: 'status', message: `${name}已提交，等待云端构建完成。` }
    if (task.result?.activationPending === true) return { kind: 'status', message: `${name}提交并核验成功，域名仍待 DNS 或证书验证。` }
    if (task.result?.needsReview === true) return { kind: 'alert', message: `${name}完成，但结果仍需人工核验，请查看日志。` }
    if (task.result?.cacheRefreshed === false) return { kind: 'alert', message: `${name}已核验成功，但本地记录缓存未刷新，请手动刷新记录。` }
    if (typeof task.result?.dnsError === 'string' && task.result.dnsError) {
      return { kind: 'alert', message: `${name}已完成，但域名同步失败：${presentError(task.result.dnsError)}` }
    }
    return { kind: 'status', message: successMessages[task.kind] || `${name}成功` }
  }
  if (task.state === 'cancelled') return { kind: 'status', message: `${name}已取消` }
  const states: Record<string, string> = { failed: '失败', partial: '部分完成', interrupted: '已中断' }
  if (states[task.state]) return { kind: 'alert', message: `${name}${states[task.state]}${task.error ? `：${presentError(task.error)}` : '，请查看日志并核对状态。'}` }
}

export function createTaskFeedbackTracker() {
  const observed = new Map<string, Task>(), notified = new Set<string>()
  function finish(task: Task) {
    if (isQuietTask(task)) return
    if (notified.has(task.taskId)) return
    const feedback = terminalFeedback(task)
    if (feedback) notified.add(task.taskId)
    return feedback
  }
  return {
    reset() { observed.clear(); notified.clear() },
    observe(tasks: Task[], enabled = true): TaskFeedback[] {
      const feedback: TaskFeedback[] = []
      for (const task of tasks) {
        const previous = observed.get(task.taskId)
        observed.set(task.taskId, task)
        // Completed history is silent; only observed activity or an accepted command emits feedback.
        if (enabled && previous && activeTaskStates.includes(previous.state)) {
          const next = finish(task)
          if (next) feedback.push(next)
        }
      }
      return feedback
    },
    accept(task: Task) {
      const current = observed.get(task.taskId)
      // A terminal SSE event can arrive before the older command response.
      const latest = current && !activeTaskStates.includes(current.state) ? current : task
      observed.set(task.taskId, latest)
      return finish(latest)
    },
  }
}
