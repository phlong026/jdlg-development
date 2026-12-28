import request from '@/utils/request'
const { get, post } = request
const serve = '/iYqueUser'

/** @typedef {{userId: string, name:string, status:number | string, position?: string}} StaffRow */

/**
 * 列表
{
  pageNum:
  pageSize:
  type:''
 }
 */
/**
 * @param {import('@/utils/http').Params} [data]
 * @returns {Promise<import('@/utils/http').ApiResponse<StaffRow[]>>}
 */
export const getList = (data) => get(`${serve}/findIYqueUserPage`, data)



/**
 * 成员同步
 * @returns
 */
export const synchIyqueUser = () => post(`${serve}/synchIyqueUser`)
