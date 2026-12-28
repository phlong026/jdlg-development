<script setup lang="ts">
import { nextTick, ref } from 'vue'
import List from './List.vue'

defineOptions({ name: 'ChatMaterials' })
const keyword = ref('')
const active = ref(0)
const list = [
  { type: '4', name: '文本', sort: 1 },
  { type: '0', name: '图片', sort: 2 },
  { type: '9', name: '图文', sort: 3 },
]
const panels = new Map<number, { search: (page: number, keyword?: string) => void }>()
function registerPanel(index: number, value: unknown) {
  if (value && typeof value === 'object' && 'search' in value && typeof value.search === 'function') {
    const search = value.search
    panels.set(index, { search: (page, text) => search(page, text) })
  } else panels.delete(index)
}

function search(pageNum: number) {
  panels.get(active.value)?.search(pageNum, keyword.value)
}
function reset() {
  keyword.value = ''
  nextTick(() => search(1))
}
defineExpose({ search, reset })
</script>

<template>
  <div>
    <van-search v-model="keyword" show-action placeholder="请输入关键词，在当前分类分组下搜索" @search="search(1)">
      <template #action>
        <span @click="search(1)">搜索</span>
        <span class="ml5" @click="reset">重置</span>
      </template>
    </van-search>
    <div class="tabs">
      <van-tabs v-model:active="active">
        <van-tab :title="item.name" v-for="(item, index) in list" :key="index">
          <List :ref="value => registerPanel(index, value)" :mediaType="item.type + ''"></List>
        </van-tab>
      </van-tabs>
    </div>
  </div>
</template>

<style lang="scss" scoped>
.van-tab__pane {
  display: flex;
}
.search {
  width: 100%;
  position: fixed;
  top: 0px;
}
.tabs {
  position: relative;
  height: calc(100vh - 54px);
  overflow: auto;
}
.page {
  height: 100vh;
  background: #f6f6f6;
}
:deep(.list) {
  padding: 10px;
  background: #fff;
  border-top: 1px solid #eee;
  .info {
    padding-top: 10px;
  }
  .action {
    padding-left: 5px;
  }
}
</style>
