import request from '@/utils/request'
const { get, post, put, delt } = request
const serve = '/iYqueTag'
/**
 * 列表
 * @param {import('@/utils/http').Params} [data]
 * @returns {Promise<import('@/utils/http').ApiResponse<import('../customerTag/tagPage').TagGroup[]>>}
 */
export const getList = (data) => {
  // 添加标签分组类型(1:客户企业标签;2:客群标签)
  return get(`${serve}/findIYqueTagGroups`, { ...data, groupTagType: 1 })
}
// 详情
/**
 * @param {import('@/utils/http').Id} id
 */
export const getDetail = (id) => get(`${serve}/getKeyWordGroupBaseInfo/${id}`)

// 删除
/**
 * @param {import('@/utils/http').Ids} ids
 */
export const del = (ids) => delt(`${serve}/${ids}`)
/**
 * 新增
 * @param {object} data
 */
export const add = (data) => {
  // 添加标签分组类型(1:客户企业标签;2:客群标签)
  return post(`${serve}`, { ...data, groupTagType: 1 })
}

// 修改
/**
 * @param {object} data
 */
export function update(data) {
  // 添加标签分组类型(1:客户企业标签;2:客群标签)
  return put(`${serve}`, { ...data, groupTagType: 1 })
}

// 同步
/**
 * @param {object} [data]
 */
export const sync = (data) => post(`${serve}/synchTags`, data)
/**
 * AI生成标签
 * @param {import('../customerTag/tagPage').Prompt} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('../customerTag/tagPage').AiGroup[]>>}
 */
export const generateTagsByAi = (data) => {
  return post(`${serve}/generateTagsByAi`, data)
}
