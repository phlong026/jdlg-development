import request from '@/utils/request'
import type { Id, Ids } from '@/utils/http'
const { get, post, del: _del } = request

const service = '/category'

export interface Category {
  id?: Id
  name: string
}

/** 列表
 */
export const getList = (mediaType: string | number) => get<Category[]>(`${service}/findIYqueCategory`, { mediaType })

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
export const save = (data: { id?: Id; name: string; mediaType: number | string }) => post(`${service}/saveOrUpdate`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)
