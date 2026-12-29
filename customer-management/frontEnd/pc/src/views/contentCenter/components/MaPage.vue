<script setup lang="ts">
import { ref } from 'vue'
import type { Dialog, DialogState } from '@/components/dialog'
import type { Id, Params } from '@/utils/http'
import { getList, del, save } from '../commonMaterial/api'
import { materialType, useCategoryQuery, type MaterialRow, type UndoSelection } from '../material'
import AddOrEditMaterialDialog from './AddOrEditMaterialDialog.vue'

const props = withDefaults(defineProps<{ type?: string; selected?: Id[] | string; isSelect?: boolean }>(), {
  type: '0', selected: '', isSelect: false,
})
const emit = defineEmits<{ selectionChange: [rows: MaterialRow[], undo: UndoSelection] }>()
const material = materialType(props.type)
const { query, rctRef, changeCategory } = useCategoryQuery(material.msgtype)
const dialogRef = ref<InstanceType<typeof AddOrEditMaterialDialog>>()

function selectionChange(rows: MaterialRow[]) {
  emit('selectionChange', rows, row => rctRef.value?.toggleRowSelection(row, false))
}
function edit(data?: Params) {
  dialogRef.value?.action(data ?? { categoryId: query.value.categoryId })
}
async function confirmMaterial({ loading, confirm }: DialogState & Pick<Dialog, 'confirm'>) {
  try {
    if (!await dialogRef.value?.validate()) return
    // BaDialog 将正在编辑的表单传给 save，校验通过后才提交。
    await confirm(save, () => rctRef.value?.getList(1))
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <LeftRightGroupListPage
    ref="lrPageRef"
    :isDisabledAction="isSelect"
    :type="type"
    moduleType="4"
    @currentChange="changeCategory">
    <RequestChartTable
      ref="rctRef"
      :isCreateRequest="false"
      :params="query"
      :request="getList"
      searchBtnType="icon"
      @selectionChange="selectionChange">
      <template #query="{ query }">
        <el-form-item label="素材标题" prop="title">
          <el-input v-model="query.title" :placeholder="'请输入素材标题'" clearable @keyup.enter="rctRef?.getList(1)" />
        </el-form-item>
      </template>

      <template #operation="{ selectedIds }" v-if="!isSelect">
        <div class="flex justify-between items-center">
          <el-button type="primary" @click="edit()">新建{{ material.name }}</el-button>
          <el-button type="primary" plain :disabled="!selectedIds?.length" @click="rctRef?.apiConfirm(del)">
            批量删除
          </el-button>
        </div>
      </template>

      <template #table="{ data }">
        <slot v-bind:list="data"></slot>

        <el-table-column label="最近更新" align="center">
          <template #default="{ row }">
            <div>{{ row.updateBy }}</div>
            <span>{{ row.updateTime }}</span>
          </template>
        </el-table-column>
        <el-table-column label="操作" v-if="!isSelect" fixed="right">
          <template #default="{ row }">
            <TableOperateBtn type="edit" @click="edit(row)">编辑</TableOperateBtn>
            <TableOperateBtn type="delete" @click="rctRef?.apiConfirm(del, row.id)">删除</TableOperateBtn>
          </template>
        </el-table-column>
      </template>
    </RequestChartTable>

    <!-- 添加或修改素材对话框 -->
    <AddOrEditMaterialDialog
      ref="dialogRef"
      :type="type"
      isGroup
      :dynamicTitle="material.name"
      @confirm="confirmMaterial" />
  </LeftRightGroupListPage>
</template>

<style lang="scss" scoped></style>
