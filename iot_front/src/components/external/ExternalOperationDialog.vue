<script setup>
import { pretty } from '../../api'
import { externalBase } from '../../externalDataApi'
import StatusDot from '../layout/StatusDot.vue'

defineProps({
  modelValue: { type: Boolean, default: false },
  title: { type: String, default: '' },
  operation: { type: String, default: 'test' },
  sample: { type: String, default: '' },
  range: { type: Array, default: () => [] },
  preview: { type: Object, default: null },
  previewItems: { type: Array, default: () => [] },
  previewPage: { type: Number, default: 1 },
  previewError: { type: String, default: '' },
  previewLoading: { type: Boolean, default: false }
})

defineEmits(['update:modelValue', 'update:sample', 'update:range', 'update:previewPage', 'execute'])
</script>

<template>
  <ui-dialog :model-value="modelValue" :title="title" width="min(900px, 94vw)" @update:model-value="$emit('update:modelValue', $event)">
    <p class="intro">
      {{
        operation === 'pull' ? '此操作创建正式拉取任务，接收到的数据会进入告警或设备业务。' : '仅预览请求与字段转换结果，不写入正式业务。'
      }}
    </p>
    <ui-form label-position="top"
      ><ui-form-item v-if="operation === 'test'" label="对方报文样例（JSON 对象或数组）"
        ><ui-input :model-value="sample" type="textarea" :rows="9" @update:model-value="$emit('update:sample', $event)" /></ui-form-item
      ><ui-form-item v-else label="拉取时间范围"
        ><ui-date-range :model-value="range" @update:model-value="$emit('update:range', $event)" /></ui-form-item
    ></ui-form>
    <p v-if="previewError" role="alert" class="failure">{{ previewError }}</p>
    <section v-if="preview" class="preview-result">
      <h3>预览 {{ preview.items?.length || 0 }} 条数据</h3>
      <article v-for="(item, index) in previewItems" :key="index" class="preview-item">
        <StatusDot
          :tone="item.error ? 'danger' : item.filtered ? 'neutral' : 'success'"
          :label="item.error ? '转换失败' : item.filtered ? '已按规则过滤' : '转换成功'"
        />
        <p v-if="item.error" class="failure">{{ item.error }}</p>
        <div class="raw-grid">
          <section>
            <h3>接收原文</h3>
            <pre>{{ pretty(item.raw) }}</pre>
          </section>
          <section>
            <h3>转换结果</h3>
            <pre>{{ pretty(item.event) }}</pre>
          </section>
        </div>
      </article>
      <ui-pagination
        v-if="preview.items?.length > 20"
        :current-page="previewPage"
        :page-size="20"
        :total="preview.items.length"
        @update:current-page="$emit('update:previewPage', $event)"
      />
      <ui-empty v-if="!preview.items?.length" description="当前样例或时间范围未提取到数据，请核对列表路径和过滤规则" />
      <details v-if="preview.raw">
        <summary>完整响应原文</summary>
        <pre>{{ pretty(preview.raw) }}</pre>
      </details>
    </section>
    <template #footer
      ><ui-button @click="$emit('update:modelValue', false)">关闭</ui-button
      ><ui-button
        v-permission="`POST ${externalBase}/endpoints/:id/${operation}`"
        type="primary"
        :loading="previewLoading"
        @click="$emit('execute')"
        >{{ operation === 'pull' ? '开始正式拉取' : '运行测试' }}</ui-button
      ></template
    >
  </ui-dialog>
</template>

<style scoped>
.intro {
  font-size: 13px;
  color: var(--text-muted);
  line-height: 1.7;
  margin: 0 0 16px;
}
.failure {
  color: var(--danger-text);
  overflow-wrap: anywhere;
}
.raw-grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 16px;
}
.raw-grid section,
.preview-result {
  min-width: 0;
}
pre {
  color: var(--text);
  max-height: 380px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  background: var(--surface-muted, var(--surface));
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: 8px;
  font-size: 12px;
  line-height: 1.6;
}
h3 {
  font-size: 13px;
  margin: 16px 0 8px;
}
summary {
  cursor: pointer;
  color: var(--text-muted);
  font-size: 13px;
  margin-top: 16px;
}
@media (max-width: 640px) {
  .raw-grid {
    grid-template-columns: 1fr;
  }
  .intro {
    font-size: 12px;
  }
}
</style>
