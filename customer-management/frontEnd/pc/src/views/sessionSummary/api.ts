import type { Params } from '@/utils/http'
import request from '@/utils/request'
const { get, post } = request

export interface SessionCustomer {
  externalUserId: string
  nickname: string
}

const service = '/kf'

/** 列表
 * @param {*} params
nickname,string,false,客户名
 */
export const getList = (data?: Params) => get(`${service}/findSummaryKfMsgs`, data)

/** 获取圈选客户列表
 * @param data
 * @returns
 */
export const findGroupAll = (data?: Params) => get<SessionCustomer[]>(`${service}/findGroupAll`, data)

/** AI会话总结
 * @returns
 */
export const summaryKfmsgByAi = (data: Params) => post(`${service}/summaryKfmsgByAi`, data)
