<template>
  <div>
    <!-- 基础素材 -->
    <CacheElTabs v-model="activeName" #="{ opened }">
      <el-tab-pane v-for="(item, index) in list" :key="index" :label="item.label">
        <component
          v-if="opened.includes(index + '')"
          :is="item.component"
          :isSelect="isSelect"
          @selectionChange="(rows: MaterialRow[], undo: UndoSelection) => isSelect && selectionChange(rows, undo, index)"></component>
      </el-tab-pane>
    </CacheElTabs>
  </div>
</template>

<script lang="ts">
import { defineComponent, markRaw } from 'vue'
import type { MaterialRow, UndoSelection } from '../material'
import Mtext from './text.vue'
import Mimage from './image.vue'
import MimageText from './imageText.vue'
export default defineComponent({
  props: {
    isSelect: { type: Boolean, default: false },
  },
  data() {
    const selected: MaterialRow[][] = []
    return {
      activeName: '0',
      list: [
        { label: '文本', name: 'text', component: markRaw(Mtext) },
        { label: '图片', name: 'image', component: markRaw(Mimage) },
        { label: '图文', name: 'imageText', component: markRaw(MimageText) },
      ],
      selected,
      reverting: false,
    }
  },
  methods: {
    selectionChange(rows: MaterialRow[], undo: UndoSelection, sourceTab?: number) {
      const tab = sourceTab ?? Number(this.activeName)
      if (this.reverting) return
      const previous = this.selected[tab] ?? []
      const otherCount = this.selected.reduce((count, items, index) => count + (tab === index ? 0 : items.length), 0)
      if (otherCount + rows.length > 9) {
        this.$sdk.msgError('最多只能选择9个素材')
        this.reverting = true
        try {
          for (const row of rows) {
            if (!previous.some(item => item.id === row.id)) undo(row)
          }
        } finally {
          this.reverting = false
        }
        return
      }
      this.selected[tab] = rows
      this.$emit('selectionChange', this.selected.flat())
    },
  },
  created() {
    this.$store.setBusininessDesc(
      `
      <div>文本、图片等基础素材，可直接用于聊天话术、欢迎语等场景</div>
    `,
    )
  },
})
</script>

<style></style>
