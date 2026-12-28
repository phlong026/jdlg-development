<script lang="ts">
const dict = {
  edit: {
    icon: 'el-icon-edit',
    content: '编辑',
  },
  delete: {
    icon: 'el-icon-delete',
    content: '删除',
  },
  detail: {
    icon: 'el-icon-view',
    content: '详情',
  },
  copy: {
    icon: 'el-icon-CopyDocument',
    content: '复制',
  },
}
</script>
<script setup lang="ts">
import { computed, type PropType } from 'vue'

const props = defineProps({
  isText: {
    type: Boolean,
    default: false,
  },
  icon: {
    type: String,
    default: '',
  },
  type: {
    type: String as PropType<keyof typeof dict>,
    validator(value) {
      // 这个值必须匹配下列字符串中的一个
      return typeof value === 'string' && Object.keys(dict).includes(value)
    },
  },
  content: {
    type: String,
    default: '',
  },
  disabled: {
    type: Boolean,
    default: false,
  },
  disabledTip: {
    type: Boolean,
    default: true,
  },
})

const preset = computed(() => props.type ? dict[props.type] : undefined)
</script>

<template>
  <div class="TableOperateBtn">
    <el-tooltip
      effect="dark"
      :content="$slots.default?.()[0].children || preset?.content || content"
      placement="top"
      :disabled="disabledTip"
      v-bind="Object.assign({}, $attrs, { class: '', style: '' })">
      <el-button
        text
        :disabled="disabled"
        :icon="isText ? '' : icon || preset?.icon"
        :title="$slots.default?.()[0].children || preset?.content || content">
        <template #default v-if="isText">
          {{ $slots.default?.()[0].children || preset?.content || content }}
        </template>
      </el-button>
    </el-tooltip>
  </div>
</template>

<style lang="scss" scoped>
.TableOperateBtn {
  display: inline-block;
  + .TableOperateBtn {
    margin-left: 10px;
  }
  .el-button {
    // font-size: 18px;
  }
}
</style>
