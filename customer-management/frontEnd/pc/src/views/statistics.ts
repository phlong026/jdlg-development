import { ref } from 'vue'
import { useRoute } from 'vue-router'
import type { ApiResponse, Params } from '@/utils/http'

export type Card = { title: string; value: number | string; tips?: string }
export type ComplaintTotals = {
  complaintTotalNumber: number
  noComplaintTotalNumber: number
  yesComplaintTotalNumber: number
  tdComplaintTotalNumber: number
  tdNoComplaintTotalNumber: number
  tdYesComplaintTotalNumber: number
}
export type ChartData = { xdata: string[]; series: number[][] }

export function dealDataTrend(data: ChartData, series: number[][], xData: string[]) {
  xData.splice(0, xData.length, ...data.xdata)
  series.splice(0, series.length, ...data.series)
}

export function statisticId() {
  const id = useRoute().query.id
  if (Array.isArray(id)) throw new Error('统计对象只能选择一个')
  return id ?? undefined
}

type StatisticRequest = (id: string | undefined, filters: Params) => Promise<ApiResponse<Partial<ComplaintTotals>>>

// 兼容旧接口返回的字段。接口失败或未提供指标时，不将缺失数据当成零。
export function useCards(request: StatisticRequest, metrics: [string, keyof ComplaintTotals][]) {
  const id = statisticId()
  const loading = ref(false)
  const cardData = ref<Card[]>([])
  let latest = 0
  async function load(filters: Params = {}) {
    const current = ++latest
    loading.value = true
    try {
      const { data } = await request(id, filters)
      if (current === latest) cardData.value = metrics.map(([title, key]) => ({ title, value: data?.[key] ?? '暂无数据' }))
    } catch (error) {
      if (current === latest) cardData.value = []
      console.error(error)
    } finally {
      if (current === latest) loading.value = false
    }
  }
  load()
  return { id, cardData, loading, load }
}

export function useComplaintCards(request: StatisticRequest) {
  return useCards(request, [
    ['客户投诉总数', 'complaintTotalNumber'],
    ['待处理投诉总数', 'noComplaintTotalNumber'],
    ['已处理投诉总数', 'yesComplaintTotalNumber'],
    ['今日客户投诉总数', 'tdComplaintTotalNumber'],
    ['今日待处理投诉数', 'tdNoComplaintTotalNumber'],
    ['今日已处理投诉数', 'tdYesComplaintTotalNumber'],
  ])
}
