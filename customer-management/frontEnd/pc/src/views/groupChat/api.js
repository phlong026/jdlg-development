import request from '@/utils/request'
const { get, post, put, delt } = request
const serve = '/iYqueChat'
const tagService = '/iYqueTag'
/**
 * 列表
 * @param {import('@/utils/http').Params} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./model').Chat[]>>}
 */
export const getList = (data) => get(`${serve}/findIYqueChatPage`, data)



/**
 * 客群同步
 * @returns
 */
export const synchIyqueChat = () => post(`${serve}/synchIyqueChat`)
/**
 * 获取客群标签列表
 * @param {import('@/utils/http').Params} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./model').GroupTag[]>>}
 */
export const getGroupTags = (data) => get(`${tagService}/findIYqueTag`, { ...data, groupTagType: 2 })
/**
 * 为客群打标签
 * @param {import('./model').GroupUpdate} data
 */
export const tagGroups = (data) => post(`${serve}/tagGroups`, data)
