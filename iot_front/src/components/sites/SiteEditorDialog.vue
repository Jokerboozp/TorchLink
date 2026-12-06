<script setup>
defineProps({
  visible: { type: Boolean, default: false },
  kind: { type: String, default: 'unit' },
  kindLabel: { type: String, default: '' },
  saving: { type: Boolean, default: false },
  error: { type: String, default: '' },
  form: { type: Object, required: true },
  units: { type: Array, default: () => [] },
  devices: { type: Array, default: () => [] },
  devicesLoading: { type: Boolean, default: false },
  pointBuildings: { type: Array, default: () => [] },
  pointFloors: { type: Array, default: () => [] },
  floorLabel: { type: Function, required: true }
})

defineEmits(['close', 'save', 'device-search'])
</script>

<template>
  <ui-dialog
    :model-value="visible"
    :title="`${form.id ? '编辑' : '新增'}${kindLabel}`"
    width="min(620px,94vw)"
    @update:model-value="value => value || $emit('close')"
  >
    <ui-alert v-if="error" type="error" :title="error" :closable="false" class="site-gap" />
    <ui-form label-position="top" :disabled="saving">
      <template v-if="kind === 'unit'">
        <div class="site-form-grid">
          <ui-form-item label="单位名称" required><ui-input v-model="form.name" maxlength="100" /></ui-form-item>
          <ui-form-item label="单位编码"><ui-input v-model="form.code" maxlength="64" placeholder="例如统一社会信用代码" /></ui-form-item>
          <ui-form-item label="联系人"><ui-input v-model="form.contact" maxlength="50" /></ui-form-item>
          <ui-form-item label="联系电话"><ui-input v-model="form.phone" maxlength="32" /></ui-form-item>
        </div>
        <ui-form-item label="地址"><ui-input v-model="form.address" maxlength="200" /></ui-form-item>
        <ui-form-item label="备注"><ui-input v-model="form.notes" type="textarea" :rows="2" maxlength="500" /></ui-form-item>
      </template>
      <template v-else-if="kind === 'building'">
        <ui-form-item label="所属单位" required
          ><ui-select v-model="form.unitId" filterable
            ><ui-option v-for="item in units" :key="item.id" :value="item.id" :label="item.name" /></ui-select
        ></ui-form-item>
        <div class="site-form-grid">
          <ui-form-item label="建筑名称" required><ui-input v-model="form.name" maxlength="100" /></ui-form-item>
          <ui-form-item label="地址"><ui-input v-model="form.address" maxlength="200" /></ui-form-item>
          <ui-form-item label="地上层数"><ui-input-number v-model="form.aboveFloors" :min="0" :max="300" :precision="0" /></ui-form-item>
          <ui-form-item label="地下层数"><ui-input-number v-model="form.belowFloors" :min="0" :max="20" :precision="0" /></ui-form-item>
        </div>
        <ui-form-item label="备注"><ui-input v-model="form.notes" type="textarea" :rows="2" maxlength="500" /></ui-form-item>
      </template>
      <template v-else-if="kind === 'floor'">
        <div class="site-form-grid">
          <ui-form-item label="楼层名称" required
            ><ui-input v-model="form.name" maxlength="50" placeholder="例如 3F、B1、屋面" /></ui-form-item
          ><ui-form-item label="楼层序号"><ui-input-number v-model="form.level" :min="-20" :max="300" :precision="0" /></ui-form-item>
        </div>
        <small class="site-hint">序号用于排序，地下层填负数。</small>
      </template>
      <template v-else-if="kind === 'point'">
        <ui-form-item label="设备" required
          ><ui-select
            v-model="form.deviceId"
            filterable
            remote
            :loading="devicesLoading"
            placeholder="输入设备名称或编号搜索"
            @search="$emit('device-search', $event)"
            ><ui-option
              v-for="item in devices"
              :key="item.id"
              :label="`${item.name || item.id} · ${item.id}`"
              :value="item.id" /></ui-select
        ></ui-form-item>
        <ui-form-item label="部件编号（可选）"
          ><ui-input v-model="form.componentId" maxlength="128" placeholder="消防主机下的回路/点位编号；留空表示设备本身"
        /></ui-form-item>
        <ui-form-item label="点位名称"><ui-input v-model="form.name" maxlength="100" placeholder="例如 三层东侧走廊" /></ui-form-item>
        <div class="site-form-grid">
          <ui-form-item label="单位" required
            ><ui-select
              v-model="form.unitId"
              filterable
              @change="
                () => {
                  form.buildingId = ''
                  form.floorId = ''
                }
              "
              ><ui-option v-for="item in units" :key="item.id" :value="item.id" :label="item.name" /></ui-select
          ></ui-form-item>
          <ui-form-item label="建筑"
            ><ui-select v-model="form.buildingId" clearable filterable @change="form.floorId = ''"
              ><ui-option v-for="item in pointBuildings" :key="item.id" :value="item.id" :label="item.name" /></ui-select
          ></ui-form-item>
          <ui-form-item label="楼层"
            ><ui-select v-model="form.floorId" clearable :disabled="!form.buildingId"
              ><ui-option v-for="item in pointFloors" :key="item.id" :value="item.id" :label="floorLabel(item)" /></ui-select
          ></ui-form-item>
        </div>
        <small class="site-hint">设备本身（不填部件）的单位决定按单位授权的范围；更换楼层会清除原平面图位置。</small>
      </template>
    </ui-form>
    <template #footer
      ><ui-button :disabled="saving" @click="$emit('close')">取消</ui-button
      ><ui-button type="primary" :loading="saving" @click="$emit('save')">保存</ui-button></template
    >
  </ui-dialog>
</template>

<style scoped>
.site-hint {
  color: var(--text-muted);
  font-size: 12px;
}
.site-gap {
  margin: var(--space-3) 0;
}
.site-form-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--space-3);
}
@media (max-width: 767px) {
  .site-form-grid {
    grid-template-columns: 1fr;
  }
}
</style>
