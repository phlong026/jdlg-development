<template>
  <div v-if="!item.meta?.hidden">
    <app-link v-if="isLeafMeu(item)" :to="resolvePath('', item.query)">
      <el-menu-item style="justify-content: center" v-if="item.meta" :index="resolvePath('')">
        <div class="menu-title" :style="{ padding: `0px ${15 * Number(level)}px` }">{{ item.meta.title }}</div>
      </el-menu-item>
    </app-link>

    <el-sub-menu v-else :index="resolvePath(item.path)">
      <template #title>
        <div class="menu-title" :style="{ padding: `0px ${15 * Number(level)}px` }" v-if="item.meta">
          {{ item.meta.title }}
        </div>
      </template>
      <SidebarItem
        v-for="child in item.children"
        :key="child.path"
        :is-nest="true"
        :level="~~Number(level) + 1"
        :item="child"
        :base-path="menuPath(child.path)"
        class="nest-menu" />
    </el-sub-menu>
  </div>
</template>

<script lang="ts">
import { defineComponent, type PropType } from 'vue'
import type { RouteMeta, LocationQueryRaw } from 'vue-router'
import path from 'path-browserify'
import { isExternal } from '@/utils/validate'
// import Item from './Item'
import AppLink from './Link.vue'
// import FixiOSBug from './FixiOSBug'

type SidebarEntry = {
  path: string
  query?: string
  meta?: RouteMeta
  children?: SidebarEntry[]
  alwaysShow?: boolean
  noShowingChildren?: boolean
}

export default defineComponent({
  name: 'SidebarItem',
  components: { AppLink },
  // mixins: [FixiOSBug],
  props: {
    // route object
    item: {
      type: Object as PropType<SidebarEntry>,
      required: true,
    },
    level: {
      type: [String, Number],
      default: 1,
    },
    isNest: {
      type: Boolean,
      default: false,
    },
    basePath: {
      type: String,
      default: '',
    },
  },
  methods: {
    isLeafMeu(item: SidebarEntry) {
      // 有可见子项时保留父级子菜单。全部隐藏则直接链接到父级。
      const leaf = item.children
        ? !item.children.some(child => !child.meta?.hidden)
        : !item.alwaysShow || item.noShowingChildren
      if (!leaf) this.$emit('openeds', this.resolvePath(item.path))
      return leaf
    },
    menuPath(routePath: string) {
      const resolved = this.resolvePath(routePath)
      return typeof resolved === 'string' ? resolved : resolved.path
    },
    resolvePath(routePath: string, routeQuery?: string) {
      if (isExternal(routePath)) {
        return routePath
      }
      if (isExternal(this.basePath)) {
        return this.basePath
      }
      if (/^\//.test(routePath)) {
        return routePath
      }
      if (routeQuery) {
        const query: LocationQueryRaw = JSON.parse(routeQuery)
        return { path: path.resolve(this.basePath, routePath), query: query }
      }
      return path.resolve(this.basePath, routePath)
    },
  },
})
</script>
