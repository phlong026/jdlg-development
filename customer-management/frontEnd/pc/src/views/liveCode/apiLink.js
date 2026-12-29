import request from '@/utils/request'
const { get, post, put, delt } = request
const serve = '/iyQue/shortLink'
/**
 * 列表
 * @param {import('@/utils/http').Params} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').CodeRow[]>>}
 */
export const getList = (data) => get(`${serve}/findIYqueShortLink`, data)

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
export const findIYqueMsgAnnexByMsgId = (id) => get(`${serve}/findIYqueMsgAnnexByMsgId/${id}`)
/**
 * @param {import('@/utils/http').Id} id
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').PeriodList>>}
 */
export const findIYqueMsgPeriodAnnexByMsgId = (id) => get(`${serve}/findIYqueMsgPeriodAnnexByMsgId/${id}`)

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
 * 同步获客外链
 * @returns
 */
export const synchShortLink = () => post(`${serve}/synchShortLink`)

/**
 * 同步指定的获客外链
 * @param {string} linkIds 获客外链ID列表，用逗号分隔
 * @returns
 */
export const synchShortLinkByLinkIds = (linkIds) => post(`${serve}/synchShortLinkByLinkIds`, null, { params: { linkIds } })
/**
 * 获取所有获客外链的configId列表
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Option[]>>}
 */
export const getShortLinkConfigIds = () => get(`${serve}/getShortLinkConfigIds`)

/**
 * 同步员工活码（联系我配置）
 * @returns
 */
export const synchUserCode = () => post(`/iyQue/userCode/synchUserCode`)

/**
 * 同步指定的员工活码配置
 * @param {string} configIds 配置ID列表，用逗号分隔
 * @returns
 */
export const synchUserCodeByConfigIds = (configIds) => post(`/iyQue/userCode/synchUserCodeByConfigIds`, null, { params: { configIds } })
/**
 * 获取所有员工活码的configId列表
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Option[]>>}
 */
export const getUserCodeConfigIds = () => get(`/iyQue/userCode/getUserCodeConfigIds`)

/**
 * 获取获客链接的客户列表
 * @param {string} linkId 获客链接ID
 * @param {number} limit 返回的最大记录数，默认100
 * @param {string} cursor 用于分页查询的游标
 * @param {import('./models').CustomerQuery} searchParams 搜索参数 { customerName, followUser, startDate, endDate }
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').CustomerPage>>}
 */
export const getCustomerList = (linkId, limit = 100, cursor, searchParams = {}) => {
    /** @type {import('./models').CustomerRequest} */
    const params = { linkId, limit }
    if (cursor) {
        params.cursor = cursor
    }

    // 添加搜索参数
    if (searchParams.customerName) {
        params.customerName = searchParams.customerName
    }
    if (searchParams.followUser) {
        params.followUser = searchParams.followUser
    }
    if (searchParams.startDate) {
        params.startDate = searchParams.startDate
    }
    if (searchParams.endDate) {
        params.endDate = searchParams.endDate
    }

    return get(`${serve}/getCustomerList`, params)
}
