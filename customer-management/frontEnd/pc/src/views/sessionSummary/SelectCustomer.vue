<script setup lang="ts">
import type { SessionCustomer } from './api'
import type { Dialog, DialogState, Selection } from '@/components/dialog'
import { getList, findGroupAll, summaryKfmsgByAi } from './api'

defineProps({
  title: {
    type: String,
    default: '选择客户',
  },
  // 是否单选
  isSigleSelect: {
    type: Boolean,
    default: false,
  },
})

const dialogRef = ref<Dialog>()
const selected = ref<SessionCustomer[]>([])
const $emit = defineEmits<{ confirm: [event: Selection<SessionCustomer>] }>()

defineExpose({
  dialogRef,
})
</script>

<template>
  <BaDialog
    ref="dialogRef"
    width="900"
    append-to-body
    :title="title"
    @confirm="({ visible, loading }: DialogState) => $emit('confirm', { visible, loading, selected })">
    <RequestChartTable
      :isSigleSelect="isSigleSelect"
      ref="rct"
      :request="findGroupAll"
      searchBtnType="icon"
      @selectionChange="(val: SessionCustomer[]) => (selected = val)">
      <template #table="{}">
        <el-table-column label="咨询客户" prop="nickname" show-overflow-tooltip>
          <template #default="{ row }">
            <div class="flex items-center">
              <el-image class="flex-none" :src="row.avatar" style="width: 50px"></el-image>
              <div class="ml10">{{ row.nickname }}</div>
            </div>
          </template>
        </el-table-column>
      </template>
    </RequestChartTable>
  </BaDialog>
</template>

<style lang="scss" scoped></style>
