import type { RouteRecordRaw } from 'vue-router'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    icon?: string
    breadcrumb?: boolean
    isNoLogin?: boolean
  }
}

export type MenuRoute = RouteRecordRaw & {
  hidden?: boolean
  alwaysShow?: boolean
  isShowChild?: boolean
  children?: MenuRoute[]
}
export type Sidebar = MenuRoute[] & { parentRoute?: MenuRoute }
