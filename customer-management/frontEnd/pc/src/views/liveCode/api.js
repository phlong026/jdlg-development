import request from '@/utils/request'
const { get, post, put, delt } = request
const serve = '/iyQue'
/**
 * 列表
 * @param {import('@/utils/http').Params} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').CodeRow[]>>}
 */
export const getList = (data) => get(`${serve}/findIYqueUserCode`, data)

// 详情
/**
 * @param {import('@/utils/http').Id} id
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').CodeRow>>}
 */
export const getDetail = (id) => get(`${serve}/findIYqueUserCode/${id}`)

// 删除
/**
 * @param {import('@/utils/http').Ids} ids
 */
export const del = (ids) => delt(`${serve}/${ids}`)

//通知下发
/**
 * @param {import('@/utils/http').Id} id
 */
export const distributeUserCode = (id) => get(`${serve}/distributeUserCode/${id}`)
/**
 * 新增
 * @param {import('./models').CodeForm} data
 */
export const add = (data) => post(`${serve}/save`, data)

// 修改
/**
 * @param {import('./models').CodeForm} data
 */
export function update(data) {
    return put(`${serve}/update`, data)
}
/**
 * @param {import('@/utils/http').Id} id
 * @returns {Promise<import('@/utils/http').ApiResponse<import('@/components/attachments').Attachment[]>>}
 */
export const findIYqueMsgAnnexByMsgId = (id) => get(`/iyQue/findIYqueMsgAnnexByMsgId/${id}`)
/**
 * @param {import('@/utils/http').Id} id
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').PeriodList>>}
 */
export const findIYqueMsgPeriodAnnexByMsgId = (id) => get(`/iyQue/findIYqueMsgPeriodAnnexByMsgId/${id}`)

//获取所有活码id与name
/**
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Option[]>>}
 */
export const findIYqueUserCodeKvs = () => get(`${serve}/findIYqueUserCodeKvs`)
/**
 * @param {import('@/utils/http').Params} [data]
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Totals>>}
 */
export const countTotalTab = (data) => get(`${serve}/countTotalTab`, data)
/**
 * @param {import('@/utils/http').Params} [data]
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Trend>>}
 */
export const countTrend = (data) => get(`${serve}/countTrend`, data)

/**
 * 同步员工活码（联系我配置）
 * @returns
 */
export const synchUserCode = () => post(`${serve}/synchUserCode`)

/**
 * 同步指定的员工活码配置
 * @param {string} configIds 配置ID列表，用逗号分隔
 * @returns
 */
export const synchUserCodeByConfigIds = (configIds) => post(`${serve}/synchUserCodeByConfigIds`, null, { params: { configIds } })
/**
 * 获取所有员工活码的configId列表
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Option[]>>}
 */
export const getUserCodeConfigIds = () => get(`${serve}/getUserCodeConfigIds`)
