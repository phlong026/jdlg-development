<script setup lang="ts">
import * as apiCategory from '@/api/category'
import { save } from './api'
import type { Id } from '@/utils/http'
import type { FormInstance } from 'element-plus'
import type { DialogSubmit, Selection } from '@/components/dialog'
import type { Material } from '../commonMaterial/api'
import AddOrEditMaterialDialog from '../components/AddOrEditMaterialDialog.vue'
import SelectMaterial from '../commonMaterial/SelectMaterial.vue'
import stores from '@/stores'
const $store = stores()
const router = useRouter()
const route = useRoute()

const isDetail = route.query.isDetail === 'true' // 是否为详情页面

const maxlength = 9 // 最大素材数量
const form = ref<{ title?: string; categoryId?: Id }>({})
const formRef = ref<FormInstance>()
const dialogRef = ref<{ action(item?: Material): void; $refs: { form: FormInstance } }>()
const dialogSelectMaterialRef = ref<InstanceType<typeof SelectMaterial>>()
const groupProps = {
  expandTrigger: 'hover',
  checkStrictly: true,
  children: 'children',
  label: 'name',
  value: 'id',
  emitPath: false,
}
const talkList = ref<Material[]>([]) // 话术素材列表
const fontType = ref('素材') // 素材类型
type MaterialType = '0' | '4' | '9'
const type = ref<MaterialType>('0') // 素材类型，0:图片；4:文本；9:图文
const tree = ref<apiCategory.Category[]>([])

function newMaterial(value: MaterialType) {
  type.value = value
  dialogRef.value?.action()
}

function editMaterial(row: Material) {
  const value = $sdk.dictMaterialType[row.msgtype]?.type
  if (value !== '0' && value !== '4' && value !== '9') return $sdk.msgError('素材类型错误')
  type.value = value
  dialogRef.value?.action(row)
}

async function confirmMaterial({ form, visible, loading }: DialogSubmit<Material>) {
  try {
    if (!(await dialogRef.value?.$refs.form.validate())) return
    const item = form.value
    if (item._index != null && item._index !== '') {
      const index = Number(item._index)
      if (!Number.isInteger(index) || !talkList.value[index]) return $sdk.msgError('请重新选择素材')
      talkList.value[index] = item
    } else {
      if (talkList.value.length >= maxlength) return $sdk.msgError('最多添加9个素材')
      talkList.value.push(item)
    }
    visible.value = false
  } finally {
    loading.value = false
  }
}

function selectMaterials({ selected, visible, loading }: Selection<Material>) {
  loading.value = false
  if (talkList.value.length + selected.length > maxlength) return $sdk.msgError('最多添加9个素材')
  talkList.value.push(...selected)
  visible.value = false
}

// 获取类目树
function getTree() {
  apiCategory.getList('13').then(({ data }) => {
    // 删除每一项的children属性
    data.forEach((item) => {
      item.children = null
    })
    tree.value = data
  })
}
getTree()

async function submit() {
  if (!(await formRef.value?.validate())) throw new Error('请检查话术表单')
  $store.loading = true
  return save({
    ...form.value,
    scriptSubs: talkList.value,
  })
    .then(() => {
      $sdk.msgSuccess('保存成功')
      // router.back()
      $store.loading = false
    })
    .finally(() => {
      $store.loading = false
    })
}

defineExpose({
  form,
  formRef,
  groupProps,
  talkList,
  submit,
})
</script>

<template>
  <div class="flex --Gap">
    <div class="flex-auto">
      <el-form
        class="g-card"
        ref="formRef"
        :model="form"
        :rules="{ title: [$sdk.ruleRequiredBlur], categoryId: [$sdk.ruleRequiredChange] }"
        label-width="100px">
        <el-form-item label="选择分组" prop="categoryId">
          <el-cascader v-model="form.categoryId" :options="tree" :props="groupProps"></el-cascader>
        </el-form-item>
        <el-form-item label="话术标题" prop="title">
          <el-input
            v-model="form.title"
            type="text"
            :maxlength="32"
            show-word-limit
            placeholder="请输入话术标题"></el-input>
        </el-form-item>
      </el-form>

      <div class="g-card">
        <div class="g-card-title">
          话术素材
          <el-popover trigger="hover" :content="'最多添加' + maxlength + '个素材'" placement="top-start">
            <template #reference>
              <el-icon-QuestionFilled class="el-icon-QuestionFilled"></el-icon-QuestionFilled>
            </template>
          </el-popover>
        </div>
        <div>
          <div class="--MarginT flex">
            <el-popover
              trigger="hover"
              :content="'最多添加' + maxlength + '个' + fontType + '，如需修改请删除已有' + fontType + '后重新尝试'"
              placement="top-start"
              :disabled="talkList?.length < maxlength">
              <template #reference>
                <el-dropdown
                  @command="newMaterial"
                  :disabled="talkList?.length > maxlength || talkList?.length === maxlength">
                  <el-button type="primary">
                    {{ '新建' + fontType }}
                  </el-button>
                  <template #dropdown>
                    <el-dropdown-menu trigger="click">
                      <el-dropdown-item :command="'4'">
                        <el-button text>文本</el-button>
                      </el-dropdown-item>
                      <el-dropdown-item :command="'0'">
                        <el-button text>图片</el-button>
                      </el-dropdown-item>
                      <el-dropdown-item :command="'9'">
                        <el-button text>图文</el-button>
                      </el-dropdown-item>
                    </el-dropdown-menu>
                  </template>
                </el-dropdown>
              </template>
            </el-popover>

            <AddOrEditMaterialDialog
              ref="dialogRef"
              :type="type"
              :dynamicTitle="$sdk.dictMaterialType[type]?.name"
              @confirm="confirmMaterial"></AddOrEditMaterialDialog>

            <el-popover
              trigger="hover"
              :content="'最多添加' + maxlength + '个' + fontType + '，如需修改请删除已有' + fontType + '后重新尝试'"
              placement="top-start"
              :disabled="talkList?.length < maxlength">
              <template #reference>
                <div class="ml20">
                  <el-button
                    @click="dialogSelectMaterialRef?.dialogRef?.open()"
                    :disabled="talkList?.length >= maxlength">
                    从素材中心选择
                  </el-button>
                </div>
              </template>
            </el-popover>

            <SelectMaterial
              ref="dialogSelectMaterialRef"
              @confirm="selectMaterials" />
          </div>
        </div>
      </div>
      <div class="g-card" v-if="talkList?.length">
        <DragTable
          :data="talkList"
          @change="talkList = $event"
          @edit="editMaterial"
          :dargAble="true" />
        <!-- :isDetail="isDetail" -->
      </div>

      <!-- <CommonTopRight>
        <el-button @click="$router.back()">取消</el-button>
        <el-button type="primary" v-loading="$store.loading" :disabled="$store.loading" @click="submit">确定</el-button>
      </CommonTopRight> -->
    </div>
    <div class="g-card flex-none mt0 w-[375px]">
      <PhoneChatList :list="talkList" />
    </div>
  </div>
</template>

<style lang="scss" scoped></style>
