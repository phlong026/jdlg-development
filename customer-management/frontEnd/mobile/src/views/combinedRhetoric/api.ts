import type { Material } from '../chat/api'
import request from '@/utils/request'
import type { Id, Ids, Query } from '@/utils/http'
const { get, post, del: _del } = request

const service = '/script'

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data: Query) => get(`${service}/findAll`, data)

/** 详情
 * @param {*} params
 */
export const getDetail = (id: Id) => get(`${service}/findSvipGroupTplById/${id}`)

/** 添加更新 */
export const save = (data: { id?: Id; categoryId?: Id; title: string; scriptSubs: Material[] }) => post(`${service}/saveOrUpdate`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)
