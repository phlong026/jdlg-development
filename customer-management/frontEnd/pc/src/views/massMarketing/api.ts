import type { ChartData, ComplaintTotals } from '../statistics'
import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, delt: _del } = request

const service = '/groupMsg'

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data?: Params) => get(`${service}/findIYqueGroupMsgPage`, data)

/** 详情
 * @param {*} params
 */
export const getDetail = (id: Id) => get<Params & { sendType?: string | number }>(`${service}/findIYqueGroupMsgById/${id}`)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)

/** save
 * @returns
 */
export const save = (data: Params) => post(`${service}/buildGroupMsg`, data)

// 建群统计-头部tab
export const getStatistic = (svipGroupId?: Id, filters: Params = {}) =>
  get<Partial<ComplaintTotals>>(`${service}/countTotalTab`, { ...filters, svipGroupId })

// 建群统计-折线图
export const getDataTrend = (data: Params) => get<ChartData>(`${service}/countTrend`, data)
