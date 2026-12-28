import request from '@/utils/request'
const { get, post, put, delt } = request
const serve = '/screenShot'
/**
 * 列表
 * @param {import('@/utils/http').Params} data
 * @returns {Promise<import('@/utils/http').ApiResponse<import('../fileSecurity/report').ReportRow[]>>}
 */
export const getList = (data) => get(`${serve}/findAll`, data)
/**
 * 同步
 * @param {import('../fileSecurity/report').Period} data
 */
export const synchInfo = (data) => post(`${serve}/synchInfo`,data)
/**
 * 企微文件操作类型
 * @returns {Promise<import('@/utils/http').ApiResponse<import('../fileSecurity/report').Option[]>>}
 */
export const getScreenShotTypes = () => get(`${serve}/getScreenShotTypes`)
