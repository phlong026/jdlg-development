import request from '@/utils/request'
import type { Params } from '@/utils/http'

const { get, post } = request

const service = '/customerInfo'
const tagService = '/iYqueTag'

export interface CustomerTag {
  id: string
  name: string
}

export interface Customer {
  customerId: string
  customerName: string
  externalUserid: string
  userId?: string
  tagIds?: string
  tagNames?: string[]
}

/** 列表
 * @param {*} params
customerName,string,false,客户名
 */
export const getList = (data?: Params) => get<Customer[]>(`${service}/findAll`, data)

/** synchCustomer
 * @returns
 */
export const synchCustomer = (data?: Params) => post(`${service}/synchCustomer`, data)

/** 获取客户标签列表
 * @returns
 */
export const getCustomerTags = (data?: Params) => get<CustomerTag[]>(`${tagService}/findIYqueTag`, data)

/** 为客户打标签
 * @param {*} params
 * externalUserid: 客户的externalUserid
 * tagIds: 标签ID数组
 * userId: 用户ID
 */
export const tagCustomers = (data: { externalUserid: string; tagIds: string[]; userId: string }) => post(`${service}/tagCustomers`, data)
