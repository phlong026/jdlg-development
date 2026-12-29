import type { Params } from '@/utils/http'
import request from '@/utils/request'
const { get } = request

export interface ServiceRecord {
  nickname: string
  externalUserId: string
}

const service = '/kf'

/** 列表
 * @param {*} params
kfName,string,false,客服名
nickname,string,false,客户名
 */
export const getList = (data?: Params) => get(`${service}/findKfMsgAll`, data)
