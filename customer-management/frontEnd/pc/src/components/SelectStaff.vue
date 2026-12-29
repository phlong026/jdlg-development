<script setup lang="ts">
import { isAxiosError } from 'axios'
import { getUserList } from '@/api/common'
const userList = ref<{ userId: string; name: string }[]>([])

async function getUserListFn() {
  try {
    const res = await getUserList()
    userList.value = res.data || []
  } catch (error) {
    // 301 的原有全局提示由请求拦截器展示。
    if (!isAxiosError(error) || error.response?.data?.code !== 301) throw error
  }
}
onMounted(getUserListFn)
</script>

<template>
  <el-select
    value-key="userId"
    multiple
    collapse-tags
    collapse-tags-tooltip
    :max-collapse-tags="3"
    placeholder="请选择"
    v-bind="$attrs">
    <el-option v-for="item in userList" :key="item.userId" :label="item.name" :value="item" />
  </el-select>
</template>

<style lang="scss" scoped></style>
