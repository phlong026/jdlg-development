import request from '@/utils/request'
import type { Id, Ids, Query } from '@/utils/http'
const { get, post, del: _del } = request

const service = '/h5Market'

export interface H5Market {
  id?: Id
  name?: string
  type?: number
  controlType?: number
  controlSubType?: number
  backgroundUrl?: string
  controlUrl?: string
  title?: string
  titleSub?: string
  guideTip?: string
  h5Url?: string
  h5QrUrl?: string
}

/** 列表
 * @param {*} params
 */
export const getList = (data: Query) => get(`${service}/findH5Markets`, data)

/** 详情
 * @param {*} params
 */
export const getDetail = (id: Id) => get<H5Market>(`${service}/findWeH5MarketById/${id}`)

/** 新增或编辑
 * @param {Object} data
 */
export const save = (data: H5Market) => post(`${service}/addOrUpdate`, data)

// export const add = (data) => post(`${service}/addSop`, data)
// export const update = (data) => post(`${service}/updateSop`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)

// 头部tab
export const getStatistic = (data: Query) => get(`${service}/findH5MarketTab`, data)

// 数据统计-折线图
export const getDataTrend = (data: Query) => get(`${service}/findH5MarketTrend`, data)

/** 数据统计-表格
 * @param {*} data
 */
export const getDataDetail = (data: Query) => get(`${service}/findH5MarketTable`, data)

//  数据统计-表格(导出)
export const getDataDetailExpor = (data: Query) => get(`${service}/export`, data, { responseType: 'blob' })
