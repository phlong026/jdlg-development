<script setup lang="ts">
import type { Material } from './api'
import type { Dialog, DialogState, Selection } from '@/components/dialog'
import index from './index.vue'
const dialogRef = ref<Dialog>()
const selected = ref<Material[]>([])
const $emit = defineEmits<{ confirm: [event: Selection<Material>] }>()

defineExpose({
  dialogRef,
})
</script>

<template>
  <BaDialog
    ref="dialogRef"
    width="1000px"
    title="选择素材"
    @confirm="({ visible, loading }: DialogState) => $emit('confirm', { visible, loading, selected })">
    <index isSelect @selection-change="(val: Material[]) => (selected = val)" />
  </BaDialog>
</template>

<style lang="scss" scoped></style>
