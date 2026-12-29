import request from '@/utils/request'
const { get, post, put, delt } = request
const serve = '/iychatCode'
/**
 * 列表
 * @param {import('@/utils/http').Params} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').ChatCode[]>>}
 */
export const getList = (data) => get(`${serve}/findIYqueChatCode`, data)

// 详情
// export const getDetail = (id) => get(`${serve}/findIYqueUserCode/${id}`)

// // 删除
/**
 * @param {import('@/utils/http').Ids} ids
 */
export const del = (ids) => delt(`${serve}/${ids}`)
/**
 * 新增
 * @param {object} data
 */
export const add = (data) => post(`${serve}/save`, data)

// 修改
/**
 * @param {object} data
 */
export function update(data) {
	return put(`${serve}/update`, data)
}

//获取企业微信群
/**
 * @returns {Promise<import('@/utils/http').ApiResponse<import('@/components/dialog').GroupRow[]>>}
 */
export const getGroupList = () => get(`${serve}/findIYqueChat`)
