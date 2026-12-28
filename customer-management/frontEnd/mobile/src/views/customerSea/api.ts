import request from '@/utils/request'
import type { Id, Ids, Query } from '@/utils/http'
const { get, post, del: _del } = request

const service = '/seas'

export interface SeaCustomer {
  id: Id
  customerName?: string
  phoneNumber?: string
  currentState: 0 | 1 | 2
}

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data: Query) => get(`${service}/findAll`, data)

/** 通过id批量提醒
 * @param {*} params
 */
export const distribute = (id: Id) => get(`${service}/distribute/${id}`)

/** 添加更新
 * @param {Object} data
 */
export const save = (data: Pick<SeaCustomer, 'id' | 'currentState'>) => post(`${service}/updateCustomerSeasState`, data)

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
export const importData = (data: { allocateUsers: { userId: Id }[]; file: File }) => {
  const formdata = new FormData()
  formdata.append('allocateUsers', JSON.stringify(data.allocateUsers))
  formdata.append('file', data.file)

  return post(`${service}/importData`, formdata)
}

// 公海下载模版
export const getExport = (data: Query) => get(`${service}/export`, data, { responseType: 'blob' })
