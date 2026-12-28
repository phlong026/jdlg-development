<script setup lang="ts">
import type { ServiceRecord } from './api'
import type { Dialog, DialogState, Selection } from '@/components/dialog'
import index from './index.vue'
const dialogRef = ref<Dialog>()
const selected = ref<ServiceRecord[]>([])
const $emit = defineEmits<{ confirm: [event: Selection<ServiceRecord>] }>()

defineExpose({
  dialogRef,
})
</script>

<template>
  <BaDialog
    ref="dialogRef"
    title="选择客户"
    append-to-body
    width="900"
    @confirm="({ visible, loading }: DialogState) => $emit('confirm', { visible, loading, selected })">
    <index isSelect @selection-change="(val: ServiceRecord[]) => (selected = val)" />
  </BaDialog>
</template>

<style lang="scss" scoped>
:deep() .g-card {
  --Padding: 0;
}
</style>
