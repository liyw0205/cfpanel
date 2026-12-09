<script setup lang="ts">
import { ExternalLink } from '@lucide/vue'
import type { AppBuildSource, GitHubSelection } from '../sourceBuildTypes'
import SourceUpdatesButton from './SourceUpdatesButton.vue'
defineProps<{ source?: AppBuildSource; canSelect?: boolean; disabled?: boolean }>()
const emit = defineEmits<{ select: [value: GitHubSelection] }>()
</script>

<template>
  <details v-if="source" class="build-source-details">
    <summary>最近源码部署尝试</summary>
    <div class="form-stack">
      <p class="meta">记录于 {{ new Date(source.recordedAt).toLocaleString() }}，不代表当前线上版本。</p>
      <SourceUpdatesButton :origin="source.receipt.origin" :can-select="canSelect" :disabled="disabled" @select="emit('select', $event)"/>
      <dl class="worker-detail-grid">
        <div><dt>源码来源</dt><dd>{{ source.receipt.origin?.type === 'github' ? source.receipt.origin.repository : '源码 ZIP' }}</dd></div>
        <div v-if="source.receipt.origin?.type === 'github'"><dt>请求版本</dt><dd>{{ source.receipt.origin.ref }}</dd></div>
        <div v-if="source.receipt.origin?.commit"><dt>固定 Commit</dt><dd><a class="action-link mono" :href="`https://github.com/${source.receipt.origin.repository}/commit/${source.receipt.origin.commit}`" target="_blank" rel="noopener noreferrer"><ExternalLink :size="16"/>{{ source.receipt.origin.commit }}</a></dd></div>
        <div><dt>部署环境</dt><dd>{{ source.environment === 'production' ? '生产' : '预览' }}{{ source.branch ? ` · ${source.branch}` : '' }}</dd></div>
        <div><dt>构建任务</dt><dd class="mono">{{ source.receipt.buildId }}</dd></div>
        <div><dt>部署任务</dt><dd class="mono">{{ source.taskId }}</dd></div>
        <div><dt>项目根目录</dt><dd>{{ source.receipt.params.root }}</dd></div>
        <div><dt>配置文件 / 环境</dt><dd>{{ source.receipt.params.config || '无' }} / {{ source.receipt.params.environment || '默认' }}</dd></div>
        <div><dt>构建命令</dt><dd class="mono">{{ source.receipt.params.command || '无' }}</dd></div>
        <div><dt>依赖安装</dt><dd>{{ source.receipt.params.install ? 'npm ci' : '未安装' }}</dd></div>
        <div><dt>入口 / 输出目录</dt><dd>{{ source.receipt.params.entry || source.receipt.params.output }}</dd></div>
        <div v-if="source.receipt.params.assets"><dt>静态资源目录 / 绑定</dt><dd>{{ source.receipt.params.assets.directory }} / {{ source.receipt.params.assets.binding || '无代码绑定' }}</dd></div>
        <div v-if="source.receipt.params.services?.length"><dt>构建时服务配置</dt><dd><p v-for="item in source.receipt.params.services" :key="item.name">{{ item.name }} → {{ item.service }}{{ item.entrypoint ? ` / ${item.entrypoint}` : '' }}</p></dd></div>
        <div v-if="source.receipt.params.queueConsumers?.length"><dt>构建时消费者草稿</dt><dd><p v-for="item in source.receipt.params.queueConsumers" :key="item.queueName">{{ item.queueName }}{{ item.deadLetterQueue ? ` · 死信 ${item.deadLetterQueue}` : '' }}</p></dd></div>
        <div><dt>Wrangler</dt><dd>{{ source.receipt.wrangler }}</dd></div>
        <div><dt>源码 SHA256</dt><dd class="mono">{{ source.receipt.params.sourceId }}</dd></div>
        <div><dt>产物 SHA256</dt><dd class="mono">{{ source.receipt.artifactSha256 }}</dd></div>
        <div><dt>构建镜像</dt><dd class="mono">{{ source.receipt.image }}</dd></div>
      </dl>
    </div>
  </details>
</template>

<style scoped>
.build-source-details { border-top: 1px solid var(--line); padding-top: 16px; overflow-wrap: anywhere; }
.build-source-details summary { cursor: pointer; font-size: 14px; line-height: 20px; font-weight: 600; margin-bottom: 16px; }
.build-source-details :is(dd, a) { min-width: 0; overflow-wrap: anywhere; }
</style>
