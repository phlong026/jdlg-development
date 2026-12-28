import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, delt: _del } = request

export interface HotWord {
  id: Id
  hotWord: string
}

export type TopWord = { hotWord: string; hotWordDiscussNumber: number }

const service = '/hotWord'

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data?: Params) => get<HotWord[]>(`${service}/findIYqueHotWord`, data)

/** 详情
 * @param {*} params
 */
export const getDetail = (id: Id) => get(`${service}/findSvipGroupTplById/${id}`)

/** 添加更新
 * @param {Object} data
{
    "id": "string",
    "categoryId": "string",
    "hotWord": "string",
    "nearHotWord": "string"
}
 */
export const save = (data: Params) => post(`${service}/saveOrUpdate`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)

//
const service1 = '/analysisHotWord'

// 头部tab
export const getStatistic = () => get<{ discussTotalNumber: number }>(`${service1}/findHotWordTab`)

/** 热词top5
 * @param data
startTime,string,false,,,开始时间
endTime,string,false,,,结束时间
 */
export const hotWordTop5 = (data: Params) => get<TopWord[]>(`${service1}/hotWordTop5`, data)

/** 热词分类top5
 * @param data
categoryId,string,false,,,分类id
startTime,string,false,,,开始时间
endTime,string,false,,,结束时间
 */
export const hotWordCategoryTop5 = (data: Params) => get<TopWord[]>(`${service1}/hotWordCategoryTop5`, data)

/** 获取热词讨论明细
 * @param data
categoryId,string,false,,,分类id
hotWordId,string,false,,,热词id
startTime,string,false,,,开始时间
endTime,string,false,,,结束时间
pageNum,number,false,,,当前页从1开始
pageSize,number,false,,,每页显示条数
 */
export const findAll = (data: Params) => get(`${service1}/findAll`, data)


/**
 *
 * @returns ai热词分析
 */
export const aiHotWordAnalysis = (data: Params) => get(`${service1}/aiHotWordAnalysis`,data)
