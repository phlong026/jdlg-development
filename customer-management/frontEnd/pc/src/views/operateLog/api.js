import request from '@/utils/request'
const { get, post, put, delt: _del } = request
const serve = '/log'

/**
 * 列表
{
  pageNum:
  pageSize:
 }
 */
/** @param {import('@/utils/http').Params} [data] */
export function getList(data) {
  return get(`${serve}/findAll`, data)
}

/** 获取类型
 * @returns
 */
/**
 * @param {{operateType:string}} data
 * @returns {Promise<import('@/utils/http').ApiResponse<{val:string | number, value:string, subCode:string | number}[]>>}
 */
export function findOperateLogTypes(data) {
  return get(`${serve}/findOperateLogTypes`, data)
}

// 详情
/** @param {import('@/utils/http').Id} id */
export function getDetail(id) {
  return get(`${serve}/get/${id}`)
}

// 删除
/** @param {import('@/utils/http').Ids} id */
export function del(id) {
  return _del(`${serve}/removeWeError/${id}`)
}

/**
 * 同步操作日志
 * @returns
 */
/** @param {{operateType:string}} data */
export function synchOperateLog(data) {
  return post(`${serve}/synchOperateLog`, data)
}

// 修改
/** @param {import('@/utils/http').Params} data */
export function update(data) {
  return put(`${serve}/update`, data)
}
