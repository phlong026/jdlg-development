<script setup lang="ts">
import { nextTick, reactive, ref, shallowRef } from 'vue'
import type { Selection } from '@/components/dialog'
import type RequestChartTable from '@/components/RequestChartTable.vue'
import { useRoute } from 'vue-router'
import * as api from './api'
import * as apiCategory from './apiCategory'

import SelectHotWord from './SelectHotWord.vue'
import synch from './synch.vue'

const loading = ref(false)
const query = ref<{ _name?: string; hotWordId?: string; hotWordIds?: string }>({})
const cardData = ref<{ title: string; tips: string; value: number }[]>([])
const rctRef = shallowRef<InstanceType<typeof RequestChartTable>>()
const rctRef2 = shallowRef<InstanceType<typeof RequestChartTable>>()
const selectHotWordRef = shallowRef<InstanceType<typeof SelectHotWord>>()

function selectWords({ selected, visible, loading }: Selection<api.HotWord>) {
  query.value._name = selected.map(word => word.hotWord).join(',')
  query.value.hotWordIds = selected.map(word => word.id).join(',')
  visible.value = false
  loading.value = false
  nextTick(() => rctRef2.value?.getList(1))
}

function resetWords() {
  query.value._name = ''
  query.value.hotWordId = ''
  query.value.hotWordIds = ''
}

// 获取指标数据
;(function getStatistic() {
  loading.value = true
  api
    .getStatistic()
    .then(({ data }) => {
      cardData.value = [
        {
          title: '热词讨论总数',
          tips: '预设的热词讨论累计总数',
          value: data?.discussTotalNumber || 0,
        },
        // {
        //   title: '昨日热词讨论数',
        //   tips: '昨日热词讨论总数',
        //   value: data.ydDiscussTotalNumber || 0,
        // },
        // {
        //   title: '昨日客户焦点热词',
        //   tips: '昨日客户讨论热度最高的热词',
        //   value: data.ydHotWord || 0,
        // },
        // {
        //   title: '昨日客户焦点类别',
        //   tips: '昨日客户讨论热度最高的热词分组',
        //   value: data.ydHotWordCategory || 0,
        // },
      ]
    })
    .finally(() => {
      loading.value = false
    })
})()
const hotWordTop5 = ref<string[]>([])
const hotWordCategoryTop5 = ref<string[]>([])

function isTopWord(entry: unknown): entry is api.TopWord {
  return !!entry && typeof entry === 'object' && 'hotWord' in entry && typeof entry.hotWord === 'string' &&
    'hotWordDiscussNumber' in entry && typeof entry.hotWordDiscussNumber === 'number'
}

function topWordSeries(labels: typeof hotWordTop5) {
  return (data: unknown, series: unknown) => {
    if (!Array.isArray(series)) throw new TypeError('热词图表缺少数据序列')
    series.length = 0
    labels.value = []
    if (data == null) return
    if (!Array.isArray(data) || !data.every(isTopWord)) throw new TypeError('热词统计数据格式错误')
    labels.value = data.map(row => row.hotWord)
    if (data.length) series.push(data.map(row => row.hotWordDiscussNumber))
  }
}

const dealDataConversionTop = topWordSeries(hotWordTop5)
const dealDataWordCategoryTop5 = topWordSeries(hotWordCategoryTop5)
const categoryList = ref<apiCategory.Category[]>([])
apiCategory.getList().then(({ data }) => { categoryList.value = data })

// 使用 reactive 创建响应式对象
const state = reactive({
  loading: false,
  id: useRoute().query.id,
  dialogAiVisible: false,
  form: {},
})

// 方法：打开 AI 热词分析对话框
const openAIDialog = () => {
  state.form = {} // 重置表单
  state.dialogAiVisible = true // 显示对话框
}

const synchRef = shallowRef<InstanceType<typeof synch>>()
async function submitAiVisible() {
  if (!synchRef.value) return
  state.loading = true
  try {
    await synchRef.value.submit()
    state.dialogAiVisible = false
  } finally {
    state.loading = false
  }
}
</script>

<template>
  <div>
    <div class="warning">
      <a href="https://www.iyque.cn?utm_source=iyquecode" target="_blank">
        <strong>
          源雀Scrm-是基于Java源码交付的企微SCRM,帮助企业构建高度自由安全的私域平台。:https://www.iyque.cn/
        </strong>
      </a>
    </div>

    <div class="fxbw">
      <!-- 绑定点击事件到 openAIDialog 方法 -->
      <el-button type="primary" @click="openAIDialog">AI热词分析</el-button>
    </div>
    <br />

    <el-dialog title="AI会话预审" v-model="state.dialogAiVisible" width="80%" :close-on-click-modal="false">
      <!-- 使用 synch 组件，并绑定 data -->
      <synch v-if="state.dialogAiVisible" :data="state.form" ref="synchRef"></synch>

      <!-- 对话框底部按钮 -->
      <template #footer>
        <el-button @click="state.dialogAiVisible = false">取消</el-button>
        <el-button type="primary" @click="submitAiVisible" :loading="state.loading">确定</el-button>
      </template>
    </el-dialog>

    <CardGroup :data="cardData" />

    <div class="grid grid-cols-2 --Gap --MarginT">
      <RequestChartTable
        title="热词Top5"
        type="barChart"
        isTimeQuery
        :request="api.hotWordTop5"
        :option="{
          xAxis: [{ type: 'value' }],
          yAxis: [{ type: 'category', data: hotWordTop5 }],
        }"
        :dealDataFun="dealDataConversionTop"></RequestChartTable>

      <RequestChartTable
        class="mt0"
        ref="rctRef"
        title="分类热词 Top5"
        type="barChart"
        isTimeQuery
        :searchBtnType="false"
        :request="api.hotWordCategoryTop5"
        :option="{
          xAxis: [{ type: 'value' }],
          yAxis: [{ type: 'category', data: hotWordCategoryTop5 }],
        }"
        :dealDataFun="dealDataWordCategoryTop5">
        <template #queryMiddle="{ query }">
          <el-form-item label="热词分类" prop="categoryId">
            <el-select v-model="query.categoryId" :popper-append-to-body="false" @change="rctRef?.getList()">
              <el-option v-for="(item, key) in categoryList" :key="key" :label="item.name" :value="item.id" />
            </el-select>
          </el-form-item>
        </template>
      </RequestChartTable>
    </div>

    <RequestChartTable
      ref="rctRef2"
      type="table"
      title="热词讨论明细"
      isTimeQuery
      :request="api.findAll"
      :params="query"
      @reset="resetWords">
      <template #queryMiddle="{}">
        <el-form-item label="选择热词" prop="categoryId">
          <el-input
            v-model="query._name"
            placeholder="请选择热词"
            @click="selectHotWordRef?.dialogRef?.open()" />

          <SelectHotWord
            ref="selectHotWordRef"
            @confirm="selectWords"></SelectHotWord>
        </el-form-item>
      </template>

      <template #table="{ data }">
        <el-table-column label="热词讨论客户" prop="fromName"></el-table-column>
        <el-table-column label="会话员工" prop="acceptName" show-overflow-tooltip />

        <el-table-column label="热词" prop="hotWordName"></el-table-column>
        <el-table-column label="热词分类" prop="categoryName"></el-table-column>

        <el-table-column label="会话原文" prop="content" min-width="160px" show-overflow-tooltip>
          <!-- <template #default="{ row }">
            <div v-html="row.content.repleace()"></div>
          </template> -->
        </el-table-column>
        <el-table-column label="讨论时间" prop="msgTime" show-overflow-tooltip />
      </template>
    </RequestChartTable>
  </div>
</template>

<style lang="scss" scoped>
.warning {
  padding: 8px 16px;
  background-color: #fff6f7;
  border-radius: 4px;
  border-left: 5px solid #fe6c6f;
  margin: 20px 0;
  line-height: 40px;
}

.like {
  cursor: pointer;
  font-size: 25px;
  display: inline-block;
}
</style>
