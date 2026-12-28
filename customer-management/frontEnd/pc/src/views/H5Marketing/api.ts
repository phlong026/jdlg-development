import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, del: _del } = request

export interface H5Market {
  type: number
  backgroundUrl?: string
  controlType?: number
  controlSubType?: number
  controlUrl?: string
  title?: string
  titleSub?: string
  guideTip?: string
}

export type H5Totals = {
  viewTotalNumber: number
  viewTotalPeopleNumber: number
  tdViewTotalNumber: number
  tdViewTotalPeopleNumber: number
}
export type H5Trend = H5Totals & { date: string }

const service = '/h5Market'

/** 列表
 * @param {*} params
 */
export const getList = (data?: Params) => get(`${service}/findH5Markets`, data)

/** 详情
 * @param {*} params
 */
export const getDetail = (id: Id) => get<H5Market>(`${service}/findWeH5MarketById/${id}`)

/** 新增或编辑
 * @param {Object} data
 */
export const save = (data: H5Market) => post(`${service}/addOrUpdate`, data)

// export const add = (data: Params) => post(`${service}/addSop`, data)
// export const update = (data: Params) => post(`${service}/updateSop`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)

// 头部tab
export const getStatistic = (data: Params) => get<H5Totals>(`${service}/findH5MarketTab`, data)

// 数据统计-折线图
export const getDataTrend = (data: Params) => get<H5Trend[]>(`${service}/findH5MarketTrend`, data)

/** 数据统计-表格
 * @param {*} data
 */
export const getDataDetail = (data: Params) => get(`${service}/findH5MarketTable`, data)
