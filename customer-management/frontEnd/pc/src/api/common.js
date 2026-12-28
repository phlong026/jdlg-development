// @ts-check
import request from '@/utils/request'
const { get, post } = request

/** @param {FormData} data */
export const upload = (data) => post(`/file/upload`, data)

/** @typedef {{ userId: string, name: string, id?: string }} Staff */

/** @param {object} [data] */
export async function getUserList(data) {
  /** @type {import('@/utils/http').ApiResponse<Staff[]>} */
  const result = await get(`/iYqueUser/findIYqueUser`, data)
  if (result.code == 200) {
    result.data?.forEach(user => { user.id = user.userId })
  }
  return result
}

/** @param {object} [data]
 * @returns {Promise<import('@/utils/http').ApiResponse<{ id: string, name: string }[]>>} */
export const getTagList = (data) => get(`/iYqueTag/findIYqueTag`, data)

/** @returns {Promise<import('@/utils/http').ApiResponse<{ key: number, val: string }[]>>} */
export function getRemarkList() {
	return request({
		url: '/iYqueCommon/findRemarksType',
	})
}
