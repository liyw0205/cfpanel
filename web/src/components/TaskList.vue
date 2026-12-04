<script setup lang="ts">
import { CircleCheck, CircleAlert, X } from '@lucide/vue'
import { api } from '../api'
import { reportError } from '../feedback'
import type { Task } from '../types'
defineProps<{ tasks: Task[] }>()
const names: Record<string, string> = { 'cloudflared.install': 'cloudflared 安装 / 更新', 'cloudflare.login': 'Cloudflare 授权', 'cloudflare.import': '导入授权证书', 'cloudflare.clear': '清除本机授权', 'cloudflare.refresh': '刷新隧道', 'tunnel.create': '创建隧道', 'tunnel.configure': '保存隧道配置', 'tunnel.start': '启动隧道', 'tunnel.stop': '停止隧道', 'tunnel.restart': '重启隧道', 'tunnel.autostart': '更新自启策略', 'tunnel.credentials': '导入隧道凭据', 'tunnel.dns': '设置 DNS 路由', 'tunnel.delete': '删除隧道', 'tunnel.migrate': '接管旧脚本隧道' }
const states: Record<string, string> = { queued: '排队中', running: '进行中', waiting_user: '等待授权', succeeded: '已完成', failed: '失败', partial: '部分完成', cancelling: '取消中', cancelled: '已取消', interrupted: '已中断' }
const phases: Record<string, string> = { queued: '排队', preparing: '准备', downloading: '下载', verifying: '校验', switching: '替换', authorizing: '发起授权', waiting_user: '等待浏览器授权', verifying_authorization: '验证授权', saving_authorization: '保存授权', clearing_local_authorization: '清除本机证书', reading_remote_tunnels: '读取远端隧道' }
Object.assign(phases, { stopping_running_tunnels: '停止原运行隧道', switching_binary: '替换二进制', restoring_running_tunnels: '恢复原运行隧道', rolling_back: '回滚旧版本', waiting_remote_disconnect: '等待远端连接排空' })
Object.assign(phases, { checking_remote_name: '核验远端名称', creating_remote_tunnel: '创建远端隧道', saving_local_configuration: '保存本机配置', configuring_dns: '设置 DNS', starting_tunnel: '启动本机进程', stopping_tunnel: '停止本机进程', restarting_tunnel: '重启本机进程', updating_start_policy: '保存自启策略', saving_configuration: '保存配置', checking_tunnel: '核验删除目标', stopping_local_tunnel: '停止本机实例', deleting_remote_tunnel: '删除远端隧道', cleaning_local_tunnel: '清理本机文件', saving_tunnel_credentials: '保存凭据' })
Object.assign(phases, { verifying_legacy_account: '核验旧账号与远端隧道' })
async function cancel(task: Task) { try { await api(`tasks/${task.taskId}/cancel`, 'POST') } catch (e) { reportError(e) } }
</script>
<template>
  <p v-if="tasks.length === 0" class="empty">暂无任务</p>
  <article v-for="task in tasks" :key="task.taskId" class="task-row">
    <div class="task-heading"><div><strong>{{ names[task.kind] || task.kind }}</strong><span class="badge" :class="task.state"><CircleCheck v-if="task.state === 'succeeded'" :size="14"/><CircleAlert v-else-if="task.error" :size="14"/>{{ states[task.state] || task.state }}</span></div><button v-if="task.canCancel" class="icon-button quiet" title="取消任务" @click="cancel(task)"><X :size="17"/></button></div>
    <div class="meta">{{ phases[task.phase] || task.phase }} · {{ new Date(task.startedAt).toLocaleString() }}</div>
    <div v-if="task.deadlineAt && task.canCancel" class="meta">截止时间 {{ new Date(task.deadlineAt).toLocaleString() }}</div>
    <div v-if="task.total > 0" class="download-progress"><progress :value="task.bytes" :max="task.total"></progress><span>{{ (task.bytes / 1048576).toFixed(1) }} / {{ (task.total / 1048576).toFixed(1) }} MB</span></div>
    <p v-if="task.error" class="error">{{ task.error }}</p>
    <p v-if="task.kind === 'cloudflared.install' && task.result?.rolledBack" class="notice">已恢复旧二进制<span v-if="task.result.runtimeRestored">与原运行隧道</span></p>
    <p v-if="task.result?.recoveryRequired" class="error">恢复未完成，需要检查本机状态</p>
    <div v-if="task.result && task.kind === 'tunnel.create'" class="meta"><span v-if="task.result.tunnelCreated">远端已创建</span><span v-if="task.result.creationUncertain">远端结果待核验</span><span v-if="task.result.configReady"> · 配置就绪</span><span v-if="task.result.dnsConfigured"> · DNS 已设置</span><span v-if="task.result.started"> · 本机已启动</span><div v-if="task.result.id" class="mono">{{ task.result.id }}</div></div>
    <details v-if="task.result"><summary>任务结果</summary><pre>{{ JSON.stringify(task.result, null, 2) }}</pre></details>
  </article>
</template>
