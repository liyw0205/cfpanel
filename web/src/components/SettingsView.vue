<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { RefreshCw, Save } from '@lucide/vue'
import { ApiError, api } from '../api'
import { notify } from '../feedback'
import type { Config, PanelServiceStatus, Status } from '../types'

const props = defineProps<{ config: Config; status?: Status; platform: string; maintenance: boolean; managedTunnels: boolean }>()
const emit = defineEmits<{ changed: [config: Config] }>()
const copy = (config: Config): Config => JSON.parse(JSON.stringify(config))
const draft = ref(copy(props.config)), original = ref(JSON.stringify(props.config))
const busy = ref(false), error = ref(''), serverConflict = ref(false), restartRequired = ref(!!props.status?.restartRequired)
const panelService = ref<PanelServiceStatus | null>(null), serviceBusy = ref(false), serviceError = ref('')
const dirty = computed(() => JSON.stringify(draft.value) !== original.value)
const conflict = computed(() => serverConflict.value || draft.value.revision !== props.config.revision)
const systemdSupported = computed(() => props.platform.startsWith('linux/'))
const autoStartLabel = computed(() => draft.value.runtime.mode === 'systemd' ? '新隧道默认开机自启' : '新隧道默认随面板启动')

async function loadPanelService(preserveError = false) {
  serviceBusy.value = true
  if (!preserveError) serviceError.value = ''
  try { panelService.value = await api<PanelServiceStatus>('panel-service') }
  catch (e) { serviceError.value = e instanceof Error ? e.message : String(e) }
  finally { serviceBusy.value = false }
}
async function setPanelAutoStart(event: Event) {
  if (serviceBusy.value || props.maintenance) return
  const input = event.target as HTMLInputElement
  serviceBusy.value = true; serviceError.value = ''
  try {
    panelService.value = await api<PanelServiceStatus>('panel-service', 'PATCH', { enabled: input.checked })
    notify(input.checked ? '面板开机自启已开启' : '面板开机自启已关闭')
  } catch (e) {
    input.checked = !!panelService.value?.enabled
    serviceError.value = e instanceof Error ? e.message : String(e)
    await loadPanelService(true)
  } finally { serviceBusy.value = false }
}

function reset(config: Config) { draft.value = copy(config); original.value = JSON.stringify(config); serverConflict.value = false; error.value = '' }
watch(() => props.config, config => { if (!dirty.value) reset(config) })
watch(() => props.status?.restartRequired, value => { restartRequired.value = !!value })
function validOrigin(raw: string) {
  try { const url = new URL(raw); return raw.length <= 2048 && !/[\r\n\t]/.test(raw) && ['http:', 'https:'].includes(url.protocol) && !!url.hostname && !url.username && !url.password && !url.hash }
  catch { return false }
}
async function reload() {
  busy.value = true; error.value = ''
  try { const config = await api<Config>('config'); reset(config); emit('changed', config) }
  catch (e) { error.value = e instanceof Error ? e.message : String(e) }
  finally { busy.value = false }
}
async function save() {
  if (conflict.value || busy.value || props.maintenance) return
  error.value = ''
  if (!validOrigin(draft.value.tunnelDefaults.originUrl)) { error.value = '默认源站必须为不含用户凭据或片段的 HTTP(S) 地址'; return }
  busy.value = true
  try {
    const result = await api<{ config: Config; restartRequired: boolean }>('config', 'PATCH', draft.value)
    reset(result.config); restartRequired.value = result.restartRequired; emit('changed', result.config)
    notify(result.restartRequired ? '配置已保存，监听设置重启后生效' : '配置已保存')
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
    if (e instanceof ApiError && e.code === 'revision_conflict') serverConflict.value = true
  } finally { busy.value = false }
}
void loadPanelService()
</script>

<template>
  <form @submit.prevent="save">
    <fieldset class="settings-fields" :disabled="busy || maintenance">
      <section class="section"><div class="tool-frame">
        <div class="section-title"><h2>服务监听</h2><button class="icon-button quiet" type="button" title="重新载入配置" aria-label="重新载入配置" @click="reload"><RefreshCw :size="18"/></button></div>
        <dl class="details"><div><dt>实际端口</dt><dd>{{ status?.port }}</dd></div><div><dt>已保存端口</dt><dd>{{ config.server.port }}<span v-if="restartRequired" class="badge interrupted">重启待生效</span></dd></div></dl>
        <div class="form-grid"><label>监听 IP<input v-model="draft.server.bind" required spellcheck="false"/></label><label>端口<input v-model.number="draft.server.port" type="number" min="1" max="65535" step="1" required/></label><label>公开访问地址<input v-model="draft.server.publicBaseUrl" type="url" spellcheck="false"/></label></div>
      </div></section>
      <section class="section"><div class="tool-frame">
        <div class="section-title"><h2>面板服务</h2><button class="icon-button quiet" type="button" title="刷新面板服务状态" aria-label="刷新面板服务状态" :disabled="serviceBusy" @click="loadPanelService()"><RefreshCw :size="18"/></button></div>
        <dl class="details"><div><dt>数据目录</dt><dd class="mono">{{ status?.dataDir }}</dd></div></dl>
        <div v-if="!panelService && !serviceError" class="skeleton" aria-label="正在读取面板服务状态"/>
        <p v-else-if="!panelService?.supported" class="notice">{{ panelService?.error || '面板 systemd 服务仅适用于 Linux' }}</p>
        <template v-else>
          <p v-if="!panelService.installed" class="notice">{{ panelService.error || '安装程序尚未注册面板 systemd 服务' }}</p>
          <template v-else>
            <label class="check-label"><input type="checkbox" :checked="panelService.enabled" :disabled="serviceBusy || !panelService.available" @change="setPanelAutoStart"/>面板开机自启</label>
            <p class="meta">{{ panelService.scope === 'system' ? '系统级服务' : '用户级服务' }} · {{ panelService.unit }}</p>
            <p v-if="!panelService.available || panelService.error" class="notice">{{ panelService.error }}</p>
            <p v-if="!panelService.bootReady && panelService.scope === 'user'" class="notice">用户级开机自启需要管理员允许 linger</p>
          </template>
        </template>
        <p v-if="serviceError" class="error" role="alert">{{ serviceError }}</p>
      </div></section>
      <section class="section"><div class="tool-frame">
        <h2>隧道运行</h2>
        <div class="form-grid"><label>运行模式<select v-model="draft.runtime.mode" :disabled="managedTunnels"><option value="process">进程托管</option><option value="systemd" :disabled="!systemdSupported">{{ systemdSupported ? 'systemd' : 'systemd（当前平台不可用）' }}</option></select></label><label v-if="draft.runtime.mode === 'systemd'">systemd 作用域<select v-model="draft.runtime.systemdScope" :disabled="managedTunnels"><option value="user">用户级</option><option value="system">系统级</option></select></label></div>
        <p v-if="managedTunnels" class="notice">已有本机托管隧道，运行模式和作用域不可切换</p>
        <label class="check-label"><input v-model="draft.runtime.autoStartDefault" type="checkbox"/>{{ autoStartLabel }}</label>
      </div></section>
      <section class="section"><div class="tool-frame">
        <h2>新隧道默认值</h2>
        <div class="form-grid"><label>默认源站<input v-model="draft.tunnelDefaults.originUrl" type="url" required spellcheck="false"/></label><label>默认连接协议<select v-model="draft.tunnelDefaults.protocol"><option value="auto">自动</option><option value="quic">QUIC</option><option value="http2">HTTP/2</option></select></label></div>
      </div></section>
      <section class="section"><div class="tool-frame">
        <h2>版本检查</h2>
        <div class="form-grid"><label>cloudflared 检查间隔（小时）<input v-model.number="draft.cloudflared.checkIntervalHours" type="number" min="1" max="168" step="1" required/></label><label>CFPanel 检查间隔（小时）<input v-model.number="draft.update.checkIntervalHours" type="number" min="1" max="168" step="1" required/></label><label>CFPanel 更新渠道<select v-model="draft.update.channel"><option value="auto">自动</option><option value="stable">稳定版</option><option value="prerelease">预发布版</option></select></label></div>
      </div></section>
      <p v-if="conflict" class="notice">配置版本已变化，当前编辑尚未保存</p><p v-if="error" class="error" role="alert">{{ error }}</p>
      <div class="form-actions"><button class="primary" :disabled="conflict || !dirty"><Save :size="18"/>{{ busy ? '正在保存' : '保存配置' }}</button></div>
    </fieldset>
  </form>
</template>
