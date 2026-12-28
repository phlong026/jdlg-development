<!-- 下拉刷新、上拉加载列表 组件 -->
<script lang="ts">
import { defineComponent, type PropType } from 'vue'
import type { Query } from '@/utils/http'

type PageQuery = Query & { pageNum: number; pageSize: number; type: string; keywords?: string }
interface Page {
  rows?: unknown[]
  data?: unknown[]
  total?: number
  count?: number
}
interface PageResult {
  rows: unknown[]
  total: number
  resp: Page
}

export default defineComponent({
  name: 'PullRefreshScrollLoadList',
  props: {
    // 加载请求接口
    request: {
      type: Function as PropType<(query: PageQuery) => Promise<Page>>,
      required: true,
    },
    // 查询参数
    params: {
      type: Object as PropType<Query>,
      default: () => ({}),
    },
    // 是否显示搜索框
    isQuery: {
      type: Boolean,
      default: false,
    },
    // 是否禁用滚动加载
    disabled: {
      type: Boolean,
      default: false,
    },
    // 自定义的查询参数处理方法，可用于添加和修改查询参数
    dealQueryFun: {
      type: Function as PropType<(query: PageQuery) => void>,
      default: null,
    },
    // 自定义的返回数据处理方法，可用于添加和修改查询参数
    dealDataFun: {
      type: Function as PropType<(result: PageResult) => void>,
      default: null,
    },
    finishedText: {
      type: String,
      default: '没有更多了',
    },
  },
  data() {
    const list: unknown[] = []
    const query: PageQuery = { pageNum: 1, pageSize: 10, type: '' }
    return {
      loading: false,
      query,
      refreshing: false,
      finished: false,
      error: false,
      list,
    }
  },
  computed: {},
  watch: {},
  created() {
    this.getList(1)
  },
  mounted() {},
  methods: {
    getList(page?: number) {
      if (this.query.pageNum != 1 && this.disabled) {
        return
      }
      this.loading = true
      this.finished = false
      this.error = false
      if (page) this.query.pageNum = page

      Object.assign(this.query, this.params)

      this.dealQueryFun?.(this.query)

      return this.request(this.query)
        .then((resp) => {
          const rows = resp.rows ?? resp.data ?? []
          const total = resp.total ?? resp.count ?? 0
          resp.total = total
          if (this.query.pageNum == 1) {
            this.list = []
          }
          this.dealDataFun?.({ rows, total, resp })

          this.list.push(...rows)
          this.loading = false
          this.refreshing = false
          // 数据全部加载完成
          if (this.query.pageNum * this.query.pageSize >= +total) {
            if (this.list.length == 0) {
              this.query.pageNum = 1
            }
            this.finished = true
          } else {
            this.query.pageNum++
          }
        })
        .catch((error) => {
          console.log(error)
          this.error = true
          this.loading = false
          // this.finished = false
        })
    },
  },
})
</script>

<template>
  <div class="PullRefreshScrollLoadList">
    <div class="query g-margin-b" v-if="isQuery">
      <van-field v-model="query.keywords" placeholder="请输入关键词" clearable>
        <template #button>
          <van-button icon="search" @click="getList(1)" />
        </template>
      </van-field>
    </div>
    <van-pull-refresh class="h100" v-model="refreshing" success-text="刷新成功" @refresh="getList(1)">
      <van-list
        ref="scroll"
        v-model:loading="loading"
        :disabled="disabled"
        :finished="finished"
        :finished-text="list?.length ? finishedText : ''"
        v-model:error="error"
        error-text="请求失败，点击重新加载"
        @load="getList()">
        <template v-for="(item, i) in list" :key="i">
          <slot name="item" v-bind="{ item }"></slot>
        </template>

        <slot name="list" v-bind="{ list }"></slot>

        <slot name="empty" v-if="!error && !loading && !list?.length">
          <Empty />
        </slot>
      </van-list>
    </van-pull-refresh>
  </div>
</template>

<style lang="scss" scoped>
.PullRefreshScrollLoadList {
  height: 100%;
  display: flex;
  flex-direction: column;
  overflow: hidden;
}
.query {
  border: 1px solid var(--border-black-10);
  border-radius: 6px;
  overflow: hidden;
  flex: none;
}
.van-list {
  height: 100%;
  overflow: auto;
}
</style>
