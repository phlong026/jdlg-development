<script setup lang="ts">
import { dictMsgType } from '@/utils/index'

import { registerEditor, scrollToAttachment, type Attachment, type Editors, type MessageType } from './attachments'

const props = withDefaults(defineProps<{
  form?: { annexLists?: Attachment[] }
  max?: string | number
  isDetail?: boolean
}>(), { form: () => ({}), max: 9, isDetail: false })

const bottomRef = ref<HTMLElement | null>(null)
const contentFormRef = shallowRef<Editors>([])
const active = ref(0)

function add(msgtype: MessageType) {
  props.form.annexLists ??= []
  active.value = props.form.annexLists.push({ msgtype, [msgtype]: {} }) - 1
  setTimeout(() => scrollToAttachment(bottomRef.value), 100)
}

function remove(nameIndex: number) {
  $sdk.confirm().then(() => {
    const items = props.form.annexLists
    if (!items) return
    items.splice(nameIndex, 1)
    if (nameIndex <= active.value) active.value = items.length - 1
  })
}

defineExpose({
  contentFormRef,
})
</script>

<template>
  <div>
    <el-popover
      v-if="!isDetail"
      trigger="hover"
      :content="'最多添加' + max + '个'"
      placement="top-start"
      :disabled="(form.annexLists?.length ?? 0) < +max">
      <template #reference>
        <el-dropdown @command="add" :disabled="(form.annexLists?.length ?? 0) >= +max">
          <el-button type="primary" class="mb10">添加</el-button>
          <template #dropdown>
            <el-dropdown-menu trigger="click">
              <el-dropdown-item v-for="(item, index) in dictMsgType" :key="index" :command="item.type">
                <el-button text>{{ item.name }}</el-button>
              </el-dropdown-item>
            </el-dropdown-menu>
          </template>
        </el-dropdown>
      </template>
    </el-popover>
    <el-alert
      v-if="!isDetail"
      class="mb15"
      title="注: 1.图片:10MB,支持JPG,PNG格式; 2.视频:10MB,支持MP4格式; 3.普通文件:20MB"
      type="error"
      :closable="false"></el-alert>
    <el-tabs
      v-if="form.annexLists?.length"
      ref="tabs"
      v-model="active"
      type="card"
      class=""
      closable
      @tab-remove="remove">
      <el-tab-pane
        v-for="(item, index) in form.annexLists"
        :key="index"
        :label="dictMsgType[item.msgtype].name"
        :name="index">
        <MessageContentForm :type="item.msgtype" :ref="(el: unknown) => registerEditor(contentFormRef, index, el)" :form="item[item.msgtype]" />
      </el-tab-pane>
    </el-tabs>
    <div v-else-if="isDetail">暂无附件</div>
    <div ref="bottomRef"></div>
  </div>
</template>

<style lang="scss" scoped></style>
