import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, delt: _del } = request

export type Category = { id: Id; name: string }

const service = '/category'

/** 列表
 */
export const getList = (data?: Params) => get<Category[]>(`${service}/findIYqueCategory`, data)

/** 详情
 * @param {*} params
 */
export const getDetail = (id: Id) => get(`${service}/findSvipGroupTplById/${id}`)

/** 新增或更新
 * @param {Object} data
{
    "id": "string",
    "name": "string",
    "mediaType": 0 // 默认传7
}
 */
export const save = (data: Params) => post(`${service}/saveOrUpdate`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)
