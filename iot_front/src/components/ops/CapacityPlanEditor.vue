<script setup>
import FilterBar from '../layout/FilterBar.vue'
import { perDeviceLimit, presetText, rateCeiling } from '../../ops/capacity'

defineProps({
  selfOnly: { type: Boolean, default: false },
  environments: { type: Array, default: () => [] },
  environment: { type: String, default: '' },
  selectedEnv: { type: Object, default: null },
  form: { type: Object, required: true },
  advanced: { type: Boolean, default: false },
  planText: { type: String, default: '' },
  problems: { type: Array, default: () => [] },
  check: { type: Object, default: null },
  notConfigured: { type: String, default: '' },
  activeRunId: { type: String, default: '' },
  cleaningRunId: { type: String, default: '' },
  cleanupBlocked: { type: Boolean, default: false },
  busy: { type: String, default: '' },
  canValidate: { type: Boolean, default: false },
  canRun: { type: Boolean, default: false },
  canCleanup: { type: Boolean, default: false }
})

defineEmits(['update:environment', 'update:advanced', 'update:planText', 'choose-preset', 'validate', 'start'])
</script>

<template>
  <section class="cap-editor surface-panel">
    <FilterBar>
      <span v-if="selfOnly" class="cap-env-meta"
        >测试环境：本平台（{{ selectedEnv?.metricsTargets || 0 }} 个平台进程指标{{ selectedEnv?.mqtt ? ' · MQTT' : '' }}）</span
      >
      <template v-else>
        <ui-select
          :model-value="environment"
          placeholder="选择测试环境"
          aria-label="测试环境"
          :disabled="Boolean(notConfigured)"
          class="cap-env"
          @update:model-value="$emit('update:environment', $event)"
        >
          <ui-option
            v-for="env in environments"
            :key="env.name"
            :label="env.title ? `${env.name}（${env.title}）` : env.name"
            :value="env.name"
            :disabled="Boolean(env.error)"
          />
        </ui-select>
        <span v-if="selectedEnv" class="cap-env-meta"
          >Agent {{ selectedEnv.agents }} 个 · 指标目标 {{ selectedEnv.metricsTargets }} 个{{ selectedEnv.mqtt ? ' · MQTT' : ''
          }}{{ selectedEnv.tcp ? ' · TCP' : '' }}{{ selectedEnv.web ? ' · Web' : '' }}</span
        >
      </template>
      <template #actions>
        <ui-button v-if="canValidate" :loading="busy === 'validate'" :disabled="Boolean(notConfigured)" @click="$emit('validate')"
          >校验</ui-button
        >
        <ui-button
          v-if="canRun"
          type="primary"
          :loading="busy === 'start'"
          :disabled="Boolean(notConfigured || activeRunId || cleaningRunId || cleanupBlocked)"
          @click="$emit('start')"
          >启动测试</ui-button
        >
      </template>
    </FilterBar>
    <p class="cap-hint">
      测试以你的账号权限运行：自动准备测试产品 cap-standard、测试规则 cap-stress-alarm 与测试设备（前缀
      cap），测试后保留以便复测；不再需要时可删除单次运行，或清理全部测试数据。<template v-if="activeRunId"
        >当前运行 {{ activeRunId }} 结束前不能启动新的测试。</template
      ><template v-else-if="cleaningRunId">正在清理 {{ cleaningRunId }}，完成前不能启动新的测试。</template
      ><template v-if="!canRun && !canCleanup">当前账号只能查看运行与结论。</template>
    </p>
    <template v-if="canValidate || canRun">
      <div v-if="!advanced" class="cap-form">
        <div class="cap-field cap-field--wide">
          <span>测试类型</span>
          <ui-radio-group
            v-model="form.preset"
            size="small"
            class="segmented-choice-group"
            aria-label="测试类型"
            @change="$emit('choose-preset', $event)"
          >
            <ui-radio-button value="quick">快速检查</ui-radio-button>
            <ui-radio-button value="capacity">容量搜索</ui-radio-button>
            <ui-radio-button value="soak">长稳</ui-radio-button>
          </ui-radio-group>
          <small>{{
            {
              quick: '固定速率跑一档，确认链路正常，不给出最大容量',
              capacity: '从起始速率逐步加压并二分，找出稳定通过的最高速率',
              soak: '固定速率长时间运行，观察积压、时延和资源是否稳定'
            }[form.preset]
          }}</small>
        </div>
        <label class="cap-field"
          ><span>测试设备数</span><ui-input-number v-model="form.devices" :min="1" :max="10000" controls-position="right"
        /></label>
        <label class="cap-field"
          ><span>{{ form.preset === 'capacity' ? '起始速率（条/秒）' : '速率（条/秒）' }}</span
          ><ui-input-number v-model="form.startRate" :min="1" controls-position="right"
        /></label>
        <label class="cap-field"
          ><span>速率上限（条/秒）</span><ui-input-number v-model="form.maxRate" :min="1" controls-position="right" /><small
            >单台设备限速 {{ perDeviceLimit }} 条/秒，最多 {{ rateCeiling(form) }}</small
          ></label
        >
        <label class="cap-field"
          ><span>{{ form.preset === 'soak' ? '持续时长（分钟）' : '每档测量时长（分钟）' }}</span
          ><ui-input-number v-model="form.measureMinutes" :min="1" :max="1440" controls-position="right"
        /></label>
        <div class="cap-field cap-field--wide">
          <span>同时测试</span>
          <div class="cap-checks">
            <ui-checkbox v-model="form.alarms">告警触发与恢复核对</ui-checkbox>
            <ui-checkbox v-model="form.queries">管理查询</ui-checkbox>
            <ui-checkbox v-model="form.mqtt" :disabled="Boolean(selectedEnv && !selectedEnv.mqtt)">一半设备走 MQTT</ui-checkbox>
            <ui-checkbox v-model="form.realtime" :disabled="Boolean(selectedEnv && !selectedEnv.mqtt)">实时推送</ui-checkbox>
            <ui-checkbox v-model="form.exports">原文下载与回放</ui-checkbox>
            <ui-checkbox v-model="form.ai">AI 研判（真实模型，最多 20 次）</ui-checkbox>
          </div>
        </div>
        <ul v-if="problems.length" class="cap-problems">
          <li v-for="item in problems" :key="item">{{ item }}</li>
        </ul>
      </div>
      <ui-input
        v-else
        :model-value="planText"
        type="textarea"
        :rows="16"
        spellcheck="false"
        aria-label="容量测试计划 YAML"
        class="cap-plan"
        @update:model-value="$emit('update:planText', $event)"
      />
      <div class="cap-advanced">
        <ui-switch :model-value="advanced" size="small" @update:model-value="$emit('update:advanced', $event)" /><span
          >高级：直接编辑计划 YAML</span
        >
      </div>
    </template>
    <div v-if="check" class="cap-check" :class="check.valid ? 'is-ok' : 'is-bad'">
      <template v-if="check.valid">
        <strong>校验通过</strong>
        <span
          >{{ presetText[check.preset] || check.preset }} · 设备 {{ check.deviceCount }} 台<template v-if="check.rates?.length">
            · 速率 {{ check.rates.join(' / ') }} 条/秒</template
          >
          · 时长上限 {{ check.maximumWallTime }}</span
        >
        <span v-if="check.modules?.length">业务场景：{{ check.modules.join('、') }}</span>
        <span v-if="check.faults">故障动作 {{ check.faults }} 个</span>
      </template>
      <template v-else>
        <strong>计划不可运行</strong>
        <ul>
          <li v-for="(item, index) in check.errors" :key="index">{{ item }}</li>
        </ul>
      </template>
    </div>
  </section>
</template>

<style scoped>
.cap-editor {
  margin-bottom: var(--space-4);
  padding: var(--space-4);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
}
.cap-env {
  min-width: 220px;
}
.cap-env-meta {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.cap-hint {
  margin: var(--space-2) 0 var(--space-3);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
.cap-plan :deep(textarea) {
  font-family: var(--font-mono, ui-monospace, monospace);
  font-size: 12px;
}
.cap-check {
  margin-top: var(--space-3);
  padding: var(--space-3);
  border-radius: var(--radius-md);
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--font-size-sm);
}
.cap-check.is-ok {
  background: var(--success-soft, #ecfdf5);
}
.cap-check.is-bad {
  background: var(--danger-soft, #fef2f2);
}
.cap-check ul {
  margin: 0;
  padding-left: 18px;
}
.cap-form {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--space-3) var(--space-4);
  margin-top: var(--space-2);
}
.cap-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
  font-size: var(--font-size-sm);
}
.cap-field > span {
  font-weight: 600;
}
.cap-field small {
  color: var(--text-muted);
  font-size: 12px;
}
.cap-field--wide {
  grid-column: 1 / -1;
}
.cap-checks {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2) var(--space-4);
}
.cap-problems {
  grid-column: 1 / -1;
  margin: 0;
  padding-left: 18px;
  color: var(--danger-text, #b91c1c);
  font-size: var(--font-size-sm);
}
.cap-advanced {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-3);
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
@media (max-width: 767px) {
  .cap-form {
    grid-template-columns: 1fr 1fr;
  }
  .cap-env {
    min-width: 0;
    width: 100%;
  }
  .cap-editor {
    padding: var(--space-3);
  }
}
@media (max-width: 480px) {
  .cap-form {
    grid-template-columns: 1fr;
  }
}
</style>
