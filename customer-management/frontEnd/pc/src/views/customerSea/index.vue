<script setup lang="ts">
import { ref } from 'vue'
import type { DialogSubmit, Dialog } from '@/components/dialog'
import * as api from './api'

defineProps({
  type: { type: String, default: '1' },
  isSelect: { type: Boolean, default: false },
})

type ImportForm = { file: Blob; users: { userId: string; id?: string; name: string }[] }
const ImportDialogRef = ref<{ $refs: { dialogRef: Dialog } }>()
const rctRef = ref<{ getList(page: number): void }>()
async function importCustomers({ form, loading, visible }: DialogSubmit<ImportForm>) {
  try {
    await api.importData({
      allocateUsers: form.value.users.map(user => ({ userId: user.id ?? user.userId, name: user.name })),
      file: form.value.file,
    })
    rctRef.value?.getList(1)
    visible.value = false
  } finally {
    loading.value = false
  }
}

const categoryList = ref<Record<string, string>>({
  0: '待添加',
  1: '待通过',
  2: '已通过',
})
</script>

<template>
  <div>
    <RequestChartTable ref="rctRef" :params="{ operateType: type }" :request="api.getList" searchBtnType="icon">
      <template #query="{ query }">
        <el-form-item label="电话号码" prop="phoneNumber">
          <el-input v-model="query.phoneNumber" placeholder="请输入" clearable />
        </el-form-item>
        <el-form-item label="客户备注" prop="customerName">
          <el-input v-model="query.customerName" placeholder="请输入" clearable />
        </el-form-item>
        <el-form-item label="员工名称" prop="userName">
          <el-input v-model="query.userName" placeholder="请输入" clearable />
        </el-form-item>
        <el-form-item label="添加状态" prop="currentState">
          <el-select v-model="query.currentState" :popper-append-to-body="false">
            <el-option v-for="(item, key) in categoryList" :key="key" :label="item" :value="key" />
          </el-select>
        </el-form-item>
      </template>

      <template #operation="{ selectedIds, apiConfirm }" v-if="!isSelect">
        <div class="flex justify-between items-center">
          <el-button type="primary" @click="ImportDialogRef?.$refs.dialogRef.action()">导入客户</el-button>
          <ImportDialog
            ref="ImportDialogRef"
            title="导入客户"
            :downloadTemplateRequest="api.getExport"
            downloadFileName="导入客户模板.xlsx"
            :formProps="{
              rules: {
                // file: [$sdk.ruleRequiredBlur],
                users: [$sdk.ruleRequiredChange],
              },
            }"
            @confirm="importCustomers">
            <template #default="{ form }">
              <el-form-item label="选择员工" prop="users">
                <SelectStaff v-model="form.users" title="选择员工"></SelectStaff>
                <div class="g-tip">公海客户平均分配给选择的员工</div>
              </el-form-item>
            </template>
          </ImportDialog>

          <div>
            <el-button
              type="primary"
              plain
              :disabled="!selectedIds?.length"
              @click="apiConfirm(api.distribute, undefined, '是否确认批量提醒?')">
              批量提醒
            </el-button>
            <el-button type="primary" plain :disabled="!selectedIds?.length" @click="apiConfirm(api.del)">
              批量删除
            </el-button>
          </div>
        </div>
      </template>

      <template #table="{ apiConfirm }">
        <el-table-column label="电话号码" prop="phoneNumber"></el-table-column>
        <el-table-column label="客户备注" prop="customerName"></el-table-column>
        <el-table-column label="分配员工" prop="allocateUserName"></el-table-column>
        <el-table-column label="当前状态" prop="operateTypeSub">
          <template #default="{ row }">
            {{ categoryList[row.currentState] }}
          </template>
        </el-table-column>
        <el-table-column label="导入时间" prop="createTime"></el-table-column>
        <el-table-column label="操作" fixed="right">
          <template #default="{ row }">
            <TableOperateBtn @click="apiConfirm(api.distribute, row.id, '是否确认提醒?')">
              提醒
            </TableOperateBtn>
            <TableOperateBtn @click="apiConfirm(api.del, row.id)">删除</TableOperateBtn>
          </template>
        </el-table-column>
      </template>
    </RequestChartTable>
  </div>
</template>

<style lang="less" scoped></style>
