<script setup>
defineProps({
  visible: { type: Boolean, default: false },
  saving: { type: Boolean, default: false },
  form: { type: Object, required: true },
  productName: { type: Function, required: true },
  deviceRoles: { type: Object, required: true },
  gateways: { type: Array, default: () => [] },
  gatewaysLoading: { type: Boolean, default: false }
})

defineEmits(['close', 'save', 'gateway-search'])
</script>

<template>
  <ui-dialog
    :model-value="visible"
    :title="`编辑设备 · ${form.name || form.id}`"
    width="min(560px, 94vw)"
    :close-on-click-modal="false"
    :close-on-press-escape="!saving"
    :show-close="!saving"
    destroy-on-close
    @update:model-value="value => value || $emit('close')"
  >
    <ui-form :model="form" label-position="top" :disabled="saving" @submit.prevent="$emit('save')">
      <ui-form-item label="设备编号"><ui-input :model-value="form.id" disabled /></ui-form-item>
      <ui-form-item label="设备名称" required
        ><ui-input v-model="form.name" maxlength="256" placeholder="例如 一层东侧烟感"
      /></ui-form-item>
      <ui-form-item label="设备模板" required>
        <ui-input :model-value="productName(form.productId) || form.productId" disabled /><small
          >设备模板已固定，更换模板需按设备接入流程重新接入。</small
        >
      </ui-form-item>
      <ui-form-item label="设备角色">
        <ui-radio-group v-model="form.deviceRole" class="segmented-choice-group" aria-label="设备角色"
          ><ui-radio-button v-for="(text, key) in deviceRoles" :key="key" :value="key">{{ text }}</ui-radio-button></ui-radio-group
        >
      </ui-form-item>
      <ui-form-item v-if="form.deviceRole === 'CHILD'" label="所属主设备" required>
        <ui-select
          v-model="form.gatewayId"
          filterable
          remote
          :loading="gatewaysLoading"
          placeholder="输入主设备名称或编号搜索"
          @search="$emit('gateway-search', $event)"
          ><ui-option
            v-for="item in gateways"
            :key="item.id"
            :label="item.name && item.name !== item.id ? `${item.name} · ${item.id}` : item.id"
            :value="item.id"
        /></ui-select>
      </ui-form-item>
      <ui-collapse class="device-advanced">
        <ui-collapse-item title="状态、标签与备注" name="advanced">
          <ui-form-item label="启用设备"
            ><ui-switch v-model="form.status" active-value="ENABLED" inactive-value="DISABLED" active-text="已启用" inactive-text="已停用"
          /></ui-form-item>
          <div class="device-timing">
            <ui-form-item label="上报周期（秒）"
              ><ui-input-number v-model="form.reportIntervalSec" :min="10" :max="604800" clearable placeholder="沿用设备模板"
            /></ui-form-item>
            <ui-form-item label="离线容差（秒）"
              ><ui-input-number v-model="form.offlineToleranceSec" :min="0" :max="86400" clearable placeholder="沿用设备模板"
            /></ui-form-item>
          </div>
          <small class="device-timing-note">留空时使用设备模板设置；超过“上报周期 + 离线容差”未收到数据即判定离线。</small>
          <div class="device-maintenance top-gap">
            <ui-form-item label="检修屏蔽期（仅屏蔽规则及超时离线告警）">
              <div class="maintenance-actions">
                <ui-button size="small" @click="form.maintenanceUntil = Date.now() + 2 * 3600 * 1000">屏蔽 2 小时</ui-button>
                <ui-button size="small" @click="form.maintenanceUntil = Date.now() + 8 * 3600 * 1000">屏蔽 8 小时</ui-button>
                <ui-button size="small" @click="form.maintenanceUntil = Date.now() + 24 * 3600 * 1000">屏蔽 24 小时</ui-button>
                <ui-button v-if="form.maintenanceUntil > Date.now()" size="small" text @click="form.maintenanceUntil = 0"
                  >解除屏蔽</ui-button
                >
              </div>
              <small v-if="form.maintenanceUntil > Date.now()" class="device-timing-note">
                当前屏蔽至：{{ new Date(form.maintenanceUntil).toLocaleString() }}
              </small>
            </ui-form-item>
            <ui-form-item v-if="form.maintenanceUntil > Date.now()" label="屏蔽原因">
              <ui-input v-model="form.maintenanceReason" placeholder="例如：三楼装修电焊 / 探头维保测试" maxlength="120" />
            </ui-form-item>
          </div>
          <div class="device-tags">
            <p class="device-tags__title">设备标签<small>用名称和内容记录楼层、区域等检索线索</small></p>
            <div v-for="(row, index) in form.tags" :key="index" class="device-tag-row">
              <ui-input v-model="row.key" placeholder="名称，例如楼层" aria-label="标签名称" /><ui-input
                v-model="row.value"
                placeholder="内容，例如一层"
                aria-label="标签内容"
              /><ui-button size="small" plain type="danger" @click="form.tags.splice(index, 1)">移除</ui-button>
            </div>
            <ui-button size="small" @click="form.tags.push({ key: '', value: '' })">添加标签</ui-button>
          </div>
          <ui-form-item label="备注" class="top-gap"><ui-input v-model="form.description" type="textarea" :rows="2" /></ui-form-item>
        </ui-collapse-item>
      </ui-collapse>
    </ui-form>
    <template #footer
      ><ui-button :disabled="saving" @click="$emit('close')">取消</ui-button
      ><ui-button v-permission="'PUT /api/v1/device-registry/:id'" type="primary" :loading="saving" @click="$emit('save')"
        >保存设备</ui-button
      ></template
    >
  </ui-dialog>
</template>

<style scoped>
.device-advanced {
  margin-top: var(--space-1);
}
.device-tags {
  display: grid;
  gap: var(--space-2);
}
.device-tags__title {
  display: grid;
  gap: 2px;
  margin: 0;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}
.device-tags__title small {
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  font-weight: 400;
}
.device-tag-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr) auto;
  gap: var(--space-2);
  align-items: center;
}
.device-timing {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-3);
}
.device-timing-note {
  display: block;
  margin: -6px 0 var(--space-3);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
}
.top-gap {
  margin-top: var(--space-3);
}
@media (max-width: 640px) {
  .device-timing,
  .device-tag-row {
    grid-template-columns: 1fr;
  }
}
</style>
