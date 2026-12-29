import { reactive, ref } from 'vue'
import type { Params } from '@/utils/http'
import { useCards } from './statistics'
export { dealDataTrend } from './statistics'

type ServiceApi = Pick<typeof import('./customerServiceManage/api'), 'getList' | 'getStatistic' | 'getDataTrend'>

export function useServiceStatistics(api: ServiceApi) {
  const cards = useCards(api.getStatistic, [
    ['访问客户总数', 'complaintTotalNumber'],
    ['咨询客户总数', 'complaintTotalNumber'],
    ['接待客户总数', 'yesComplaintTotalNumber'],
    ['回复客户总数', 'tdComplaintTotalNumber'],
    ['今日访问客户数', 'tdNoComplaintTotalNumber'],
    ['今日咨询客户数', 'tdYesComplaintTotalNumber'],
    ['今日接待客户数', 'tdYesComplaintTotalNumber'],
    ['今日回复客户数', 'tdYesComplaintTotalNumber'],
  ])
  const chart = ref<{ getList(): void }>()
  const names = ref<string[]>([])
  const query = reactive<{ kfName: string; dateRange: [string, string] | null }>({ kfName: '', dateRange: null })
  let latest = 0
  let filters: Params = {}
  async function searchNames(kfName: string) {
    const current = ++latest
    const { data } = await api.getList({ kfName })
    if (current === latest) names.value = [...new Set(data.map(item => item.kfName))]
  }
  function search() {
    filters = {}
    if (query.kfName) filters.kfName = query.kfName
    if (query.dateRange?.length === 2) [filters.startTime, filters.endTime] = query.dateRange
    chart.value?.getList()
    return cards.load(filters)
  }
  function reset() {
    query.kfName = ''
    query.dateRange = null
    return search()
  }
  function getDataTrend(params: Params) {
    return api.getDataTrend({ ...params, ...filters })
  }
  return { ...cards, query, names, searchNames, chart, getDataTrend, search, reset }
}
