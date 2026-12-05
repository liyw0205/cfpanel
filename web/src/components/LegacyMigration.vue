<script setup lang="ts">
import { ref } from 'vue'
import { FolderInput, RefreshCw } from '@lucide/vue'
import { api } from '../api'
import { notify, reportError } from '../feedback'
import TaskList from './TaskList.vue'
import type { Task } from '../types'

type LegacyTunnel = { configFile: string; id?: string; originUrl?: string; protocol?: string; credentialsPresent: boolean; credentialsValid: boolean; ingressRules: number; adoptable: boolean; reasons?: string[]; fingerprint?: string; legacyUnit?: string; unitFragment?: string; unitState: string; unitEnabled: boolean; unitVerified: boolean }
type Preview = { directory: string; certificatePresent: boolean; certificateValid: boolean; certificateAccount?: string; items: LegacyTunnel[] }
const props = defineProps<{ tasks: Task[] }>()
const emit = defineEmits<{ changed: [] }>()
const directory = ref(''), preview = ref<Preview>(), busy = ref(false), confirmStopped = ref(false), error = ref('')

async function inspect() {
  if (!directory.value.trim()) return
  busy.value = true; error.value = ''; preview.value = undefined; confirmStopped.value = false
  try { preview.value = await api<Preview>(`migration/preview?path=${encodeURIComponent(directory.value.trim())}`) }
  catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function adopt(item: LegacyTunnel) {
  if (!preview.value || !item.id || !item.fingerprint || !confirmStopped.value) return
  busy.value = true; error.value = ''
  try {
    await api('migration/import', 'POST', { path: preview.value.directory, id: item.id, fingerprint: item.fingerprint, confirmLegacyStopped: true })
    notify(`已提交 ${item.id} 的导入任务`); confirmStopped.value = false; emit('changed')
  } catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
</script>

<template>
  <section class="section"><div class="tool-frame">
    <h2>旧配置目录</h2>
    <form class="form-grid" @submit.prevent="inspect">
      <label>绝对路径<input v-model="directory" required autocomplete="off" spellcheck="false" placeholder="/home/user/.cloudflared"/></label>
      <div class="form-actions"><button class="primary" :disabled="busy"><RefreshCw :size="17"/>扫描目录</button></div>
    </form>
    <p v-if="error" class="error" role="alert">{{ error }}</p>
  </div></section>
  <template v-if="preview">
    <section class="section">
      <div class="section-title"><h2>Cloudflare 证书</h2><span class="badge" :class="preview.certificateValid ? 'succeeded' : 'interrupted'">{{ preview.certificateValid ? '有效' : preview.certificatePresent ? '无效' : '未找到' }}</span></div>
      <dl v-if="preview.certificateValid" class="details"><div><dt>账号 ID</dt><dd class="mono">{{ preview.certificateAccount }}</dd></div></dl>
      <p class="meta mono">{{ preview.directory }}</p>
    </section>
    <section class="section"><div class="tool-frame">
      <h2>隧道配置</h2>
      <p v-if="preview.items.length === 0" class="empty">未找到 YAML 配置</p>
      <article v-for="item in preview.items" :key="item.configFile" class="task-row">
        <div class="task-heading"><div><strong>{{ item.configFile }}</strong><span class="badge" :class="item.adoptable ? 'succeeded' : 'interrupted'">{{ item.adoptable ? '可导入' : '需处理' }}</span></div></div>
        <dl class="details"><div><dt>UUID</dt><dd class="mono">{{ item.id || '未识别' }}</dd></div><div><dt>源站</dt><dd>{{ item.originUrl || '未识别' }}</dd></div><div><dt>凭据</dt><dd>{{ item.credentialsValid ? '有效' : item.credentialsPresent ? '无效' : '缺失' }}</dd></div><div><dt>Ingress 规则</dt><dd>{{ item.ingressRules }}</dd></div><div><dt>旧 systemd unit</dt><dd class="mono">{{ item.legacyUnit }} · {{ item.unitState }}{{ item.unitEnabled ? ' · 已启用' : '' }}</dd></div><div v-if="item.unitFragment"><dt>Unit 路径</dt><dd class="mono">{{ item.unitFragment }}<span v-if="!item.unitVerified">（身份不匹配）</span></dd></div></dl>
        <p v-for="reason in item.reasons" :key="reason" class="notice">{{ reason }}</p>
        <button v-if="item.adoptable" class="primary" :disabled="busy || !confirmStopped" @click="adopt(item)"><FolderInput :size="17"/>导入并接管</button>
      </article>
      <label class="check-label"><input v-model="confirmStopped" type="checkbox"/>我已手动停止并禁用旧的 cf-tunnel 服务；导入后隧道保持停止且不开启自启</label>
      <p class="notice">旧服务运行状态不会由面板修改；旧配置、证书和二进制保持不变。导入前请确认旧服务已停止，避免重复连接。</p>
      <p v-if="error" class="error" role="alert">{{ error }}</p>
    </div></section>
    <section class="section"><div class="tool-frame"><h2>迁移任务</h2><TaskList :tasks="props.tasks.filter(task => task.kind === 'tunnel.migrate')"/></div></section>
  </template>
</template>
