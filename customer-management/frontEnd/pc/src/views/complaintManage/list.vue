<script setup lang="ts">
import type { Dialog, DialogSubmit } from '@/components/dialog'
import { getList, setIYQueComplaintTip, distributeHandle, findIYQueComplaintTips, type ComplaintStaff } from './api'
const dialogRef = ref<Dialog>()
const dialogRefDetail = ref<Dialog>()
const handleState: Record<string, string> = { '1': '未处理', '2': '已处理' }

interface ComplaintAttachment { annexType: number | string }
const isComplaintEvidence = (item: ComplaintAttachment) => item.annexType == 1
const isHandlingEvidence = (item: ComplaintAttachment) => item.annexType === 2
const employees = ref<ComplaintStaff[]>([])
const selectedEmployeeName = computed(() =>
  employees.value.map(user => user.userName || user.name).filter(name => name?.trim()).join(', ') || '未设置'
)

onMounted(async () => {
  try {
    const response = await findIYQueComplaintTips()
    if (Array.isArray(response.data)) {
      employees.value = response.data.filter(user => user?.userId)
    }
  } catch (error) {
    console.error('获取员工数据失败:', error)
  }
})

async function saveNotification({ form, visible, loading }: DialogSubmit<{ users: ComplaintStaff[] }>) {
  try {
    const users = form.value.users
    if (!users?.length || users.some(user => !user?.userId)) return $sdk.msgError('请选择投诉处理人')
    const result = await setIYQueComplaintTip(users.map(({ userId }) => ({ userId })))
    if (result.code !== 200) return
    employees.value = users
    visible.value = false
    $sdk.msgSuccess()
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div :_="$store.setBusininessDesc(`<div>查看和管理客户投诉和处理详情</div>`)">
    <RequestChartTable ref="rct" :request="getList" searchBtnType="icon">
      <template #query="{ query }">
        <el-form-item label="处理状态" prop="complainType">
          <el-select v-model="query.handleState" :popper-append-to-body="false">
            <el-option v-for="(value, key) in handleState" :key="key" :label="value" :value="key" />
          </el-select>
        </el-form-item>
      </template>

      <template #operation="{ selectedIds }">
        <el-button type="primary" @click="dialogRef?.action({ users: employees })">通知配置</el-button>

        <BaDialog
          ref="dialogRef"
          title="通知配置"
          width="500"
          :formProps="{ 'label-width': 'auto' }"
          :rules="{ users: { required: true, message: '必选项', trigger: 'change' } }"
          @confirm="saveNotification">
          <template #form="{ form }">
            <el-form-item prop="users" class="w100" label="投诉处理人">
              <SelectStaff v-model="form.users"></SelectStaff>

              <div class="g-tip">
                当前投诉通知员工为:
                <el-button type="success" size="small" plain>
                  {{ selectedEmployeeName }}
                </el-button>
              </div>
            </el-form-item>
          </template>
        </BaDialog>
      </template>

      <template #table="{ data }">
        <el-table-column prop="complainTypeContent" label="投诉类型" align="center"></el-table-column>
        <el-table-column prop="complainUserPhone" label="联系方式" align="center"></el-table-column>
        <el-table-column prop="complainTime" label="投诉时间" align="center"></el-table-column>
        <el-table-column prop="groupNameRule" label="处理状态" align="center">
          <template #default="{ row }">
            {{ handleState[row.handleState] }}
          </template>
        </el-table-column>
        <el-table-column prop="handleUserName" label="处理人" align="center"></el-table-column>
        <el-table-column prop="handleTime" label="处理时间" align="center"></el-table-column>
        <el-table-column label="操作" align="center" width="280" fixed="right">
          <template #default="{ row }">
            <TableOperateBtn is-text @click="dialogRefDetail?.action(row)">详情</TableOperateBtn>
            <TableOperateBtn is-text @click="distributeHandle(row.id).then(() => msgSuccess())">通知</TableOperateBtn>
          </template>
        </el-table-column>
      </template>
    </RequestChartTable>

    <BaDialog
      ref="dialogRefDetail"
      title="详情"
      width="500"
      :formProps="{ 'label-position': 'top', style: 'display:grid;grid:auto / 1fr 1fr' }">
      <template #form="{ form }">
        <div>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">投诉类型:</span>
            </template>
            {{ handleState[form.handleState] }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">投诉时间:</span>
            </template>
            {{ form.complainTime }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">联系方式:</span>
            </template>
            {{ form.complainUserPhone ? form.complainUserPhone : '-' }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">投诉内容:</span>
            </template>
            {{ form.complainUserContent ? form.complainUserContent : '-' }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">投诉举证:</span>
            </template>
            <div class="gap10 gap5" v-if="form.complainAnnexList && form.complainAnnexList.length > 0">
              <el-image
                v-for="(item, index) in form.complainAnnexList?.filter(isComplaintEvidence)"
                :key="index"
                :src="item.annexUrl"
                style="width: 80px; height: 80px"
                fit="fill"
                :lazy="true"></el-image>
            </div>
            <template v-else>
              <!-- 当列表为空时显示 '-' -->
              <span>-</span>
            </template>
          </el-form-item>
        </div>
        <div>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">处理人:</span>
            </template>
            {{ form.handleUserName ? form.handleUserName : '-' }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">处理时间:</span>
            </template>
            {{ form.handleTime ? form.handleTime : '-' }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">处理内容:</span>
            </template>
            {{ form.handleContent ? form.handleContent : '-' }}
          </el-form-item>
          <el-form-item>
            <template #label>
              <span style="color: #ff0000; font-size: 16px">处理证明:</span>
            </template>
            <div class="gap10 gap5" v-if="form.complainAnnexList && form.complainAnnexList.length > 0">
              <!-- 渲染符合条件的图片 -->
              <el-image
                v-for="(item, index) in form.complainAnnexList.filter(isHandlingEvidence)"
                :key="index"
                :src="item.annexUrl"
                fit="fill"
                lazy></el-image>
            </div>
            <template v-else>
              <!-- 当列表为空时显示 '-' -->
              <span>-</span>
            </template>
          </el-form-item>
        </div>
      </template>
    </BaDialog>
  </div>
</template>

<style scoped lang="scss">
.custom-label {
  color: #ff0000; /* 修改为你想要的颜色 */
  font-size: 16px; /* 修改为你想要的字体大小 */
}
.code-image {
  width: 200px;
  height: 200px;
}

.code-image--small {
  width: 50px;
  height: 50px;
}
</style>
