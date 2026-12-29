<template>
  <div>
    <!-- 表格拖拽组件 -->
    <el-table :data="tableData" ref="singleTable" highlight-current-row row-key="id" class="load_table">
      <!-- <el-table-column type="index" width="50" label="序号" align="center"></el-table-column> -->
      <el-table-column label="" width="50" align="left" v-if="dargAble">
        <svg-icon icon="dragIcon" />
      </el-table-column>

      <el-table-column prop="name" label="素材" align="left">
        <template #default="{ row }">
          <el-tooltip :content="row.title" placement="top" :disabled="row.title ? row.title.length < 12 : true">
            <span class="title">{{ coverContent(row.title, 12) }}</span>
          </el-tooltip>
          <!-- 文本 -->
          <div v-if="row.msgtype === $sdk.dictMaterialType['4'].msgtype">
            <el-tooltip placement="top" :disabled="row.text.content ? row.text.content.length < 50 : true">
              <template #content><p style="white-space: pre-line">{{ row.text.content }}</p></template>
              <span class="twosplice">{{ coverContent(row.text.content, 50) }}</span>
            </el-tooltip>
          </div>
          <!-- 图片 -->
          <div v-if="row.msgtype === $sdk.dictMaterialType['0'].msgtype">
            <el-image :src="row.image.picUrl" fit="contain" class="imgsize"></el-image>
          </div>
          <!-- 图文 -->
          <div v-if="row.msgtype === $sdk.dictMaterialType['9'].msgtype" style="display: flex">
            <el-image :src="row.link.picUrl" fit="contain" class="imgsize" v-if="row.link.picUrl"></el-image>
            <div class="icon-style" v-else>
              <svg-icon class="icon-style" icon="imgText"></svg-icon>
            </div>
            <el-tooltip
              :content="row.link.desc"
              placement="top"
              :disabled="row.link.desc ? row.link.desc.length < 50 : true">
              <span class="twosplice distStyle">{{ coverContent(row.link.desc, 50) }}</span>
            </el-tooltip>
          </div>
        </template>
      </el-table-column>

      <el-table-column prop="msgtype" width="" label="类型">
        <template #default="{ row }">
          <div>
            {{ Object.values($sdk.dictMaterialType).find((e) => e.msgtype === row.msgtype)?.name || row.msgtype }}
          </div>
        </template>
      </el-table-column>

      <el-table-column prop="" label="操作">
        <template #default="{ row, $index }">
          <el-button text @click="$emit('edit', row)">编辑</el-button>
          <el-button text @click="remove($index)" v-if="!isDetail">移除</el-button>
        </template>
      </el-table-column>
    </el-table>
  </div>
</template>

<script lang="ts">
import { defineComponent, type PropType, shallowRef } from 'vue'
import type { Material } from '@/views/contentCenter/commonMaterial/api'
import Sortable from 'sortablejs'
export default defineComponent({
  props: {
    data: {
      type: Array as PropType<Material[]>,
      default: () => [],
    },
    // 是否可拖拽
    dargAble: {
      type: Boolean,
      default: false,
    },
    // 是否为详情页面
    isDetail: {
      type: Boolean,
      default: false,
    },
  },
  data() {
    return {
      tableData: [] as Material[],
      sortable: shallowRef<Sortable>(),
    }
  },
  watch: {
    data: {
      handler(val) {
        this.tableData = JSON.parse(JSON.stringify(val))
        this.tableData.forEach((item, index) => {
          item._index = index + ''
        })
      },
      immediate: true,
      deep: true,
    },
  },

  mounted() {
    if (this.dargAble) {
      this.dragSort()
    }
  },

  beforeUnmount() {
    this.sortable?.destroy()
  },
  methods: {
    remove(index: number) {
      this.tableData.splice(index, 1)
      this.$emit('change', this.tableData)
    },
    // 超过num个。。。展示
    coverContent(str: string | undefined, num: number) {
      if (str && str.length > num) {
        str = str.substr(0, num) + '...'
      }
      return str
    },
    //表格拖动排序
    dragSort() {
      const table = this.$refs.singleTable as { $el: HTMLElement }
      const el = table.$el.querySelectorAll<HTMLElement>('.el-table__body-wrapper  table > tbody')[0]

      if (!el) return
      this.sortable = Sortable.create(el, {
        ghostClass: 'sortable-ghost',

        setData: function (dataTransfer) {
          dataTransfer.setData('Text', '')
        },

        onEnd: (e) => {
          //e.oldIndex为拖动一行原来的位置，e.newIndex为拖动后新的位置

          const { oldIndex, newIndex } = e
          const inRange = (index?: number): index is number =>
            index !== undefined && Number.isInteger(index) && index >= 0 && index < this.tableData.length
          if (!inRange(oldIndex) || !inRange(newIndex)) return
          const [targetRow] = this.tableData.splice(oldIndex, 1)
          this.tableData.splice(newIndex, 0, targetRow)

          this.$emit('setData', this.tableData)
        },
      })
    },
  },
})
</script>

<style lang="scss" scoped>
.icon-style {
  width: 50px;
  height: 50px;
  align-items: center;
}
.title {
  width: 80%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: bold;
  color: var(--font-black-7);
  font-size: 12px;
}
.imgsize {
  width: 50px;
  height: 50px;
  margin-right: 10px;
}
.distStyle {
  align-items: center;
  margin-left: 10px;
}
:deep(.el-button.is-text.is-disabled) {
  color: inherit;
}
</style>
