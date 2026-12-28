import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, delt: _del } = request

export interface Material {
  msgtype: 'image' | 'text' | 'link'
  _index?: number | string
}

const service = '/material'

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data?: Params) => get(`${service}/findAll`, data)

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
