<script setup>
defineProps({
  importing: { type: Object, required: true }
})

defineEmits(['run-import'])
</script>

<template>
  <ui-dialog v-model="importing.visible" title="批量导入单位与点位" width="min(620px,94vw)" :close-on-click-modal="!importing.running">
    <p class="site-hint">
      支持 XLSX（第一个工作表）或 CSV（UTF-8 或 Excel
      默认的中文编码），首行为表头：单位名称、单位编码、单位地址、建筑名称、楼层名称、楼层序号、设备编号、部件编号、点位名称。按名称匹配已有单位、建筑和楼层，不存在时自动创建；已有点位的设备会移动到新位置。任一行有误时不保存任何数据。
    </p>
    <input type="file" accept=".xlsx,.csv" :disabled="importing.running" @change="importing.file = $event.target.files?.[0] || null" />
    <ui-alert v-if="importing.error" type="error" :title="importing.error" :closable="false" class="site-gap" />
    <ul v-if="importing.result?.errors?.length" class="site-import-errors">
      <li v-for="item in importing.result.errors" :key="item.line">第 {{ item.line }} 行：{{ item.message }}</li>
    </ul>
    <ui-alert
      v-else-if="importing.result"
      type="success"
      :closable="false"
      class="site-gap"
      :title="`已处理 ${importing.result.rows} 行：新建单位 ${importing.result.units}、建筑 ${importing.result.buildings}、楼层 ${importing.result.floors}，新增点位 ${importing.result.pointsCreated}，更新点位 ${importing.result.pointsUpdated}`"
    />
    <template #footer
      ><ui-button :disabled="importing.running" @click="importing.visible = false">关闭</ui-button
      ><ui-button type="primary" :loading="importing.running" :disabled="!importing.file" @click="$emit('run-import')"
        >开始导入</ui-button
      ></template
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
.site-import-errors {
  margin: var(--space-3) 0 0;
  padding-left: 18px;
  max-height: 220px;
  overflow: auto;
  color: var(--danger-text);
  font-size: 12px;
}
</style>
