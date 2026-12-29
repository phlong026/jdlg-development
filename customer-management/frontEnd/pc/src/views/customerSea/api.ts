import type { Id, Ids, Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post, delt: _del } = request

const service = '/seas'

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data?: Params) => get(`${service}/findAll`, data)

/** 通过id批量提醒
 * @param {*} params
 */
export const distribute = (id: Id) => get(`${service}/distribute/${id}`)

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
export const del = (ids: Ids) => _del(`${service}/batchDelete/${ids}`)

/** 公海导入
{
    "allocateUsers": [
        {
            "userId": "string"
        }
    ],
    "file": {}
}
 */
export const importData = (data: { allocateUsers: { userId: string }[]; file: Blob }) => {
  const formdata = new FormData()
  formdata.append('allocateUsers', JSON.stringify(data.allocateUsers))
  formdata.append('file', data.file)

  return post(`${service}/importData`, formdata)
}

// 公海下载模版
export const getExport = (data?: Params) => get(`${service}/export`, data, { responseType: 'blob' })
