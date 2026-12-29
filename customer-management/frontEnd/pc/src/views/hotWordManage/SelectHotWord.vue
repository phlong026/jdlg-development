<script setup lang="ts">
import type { HotWord } from './api'
import type { Dialog, DialogState, Selection } from '@/components/dialog'
import index from './index.vue'
const dialogRef = ref<Dialog>()
const selected = ref<HotWord[]>([])
const $emit = defineEmits<{ confirm: [event: Selection<HotWord>] }>()

defineExpose({
  dialogRef,
})
</script>

<template>
  <BaDialog
    ref="dialogRef"
    title="选择热词"
    @confirm="({ visible, loading }: DialogState) => $emit('confirm', { visible, loading, selected })">
    <index isSelect @selection-change="(val: HotWord[]) => (selected = val)" />
  </BaDialog>
</template>

<style lang="scss" scoped></style>
