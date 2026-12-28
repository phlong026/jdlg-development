import request from '@/utils/request'
const service = '/robot'

// 机器人管理
/**
 * 列表
 * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Robot[]>>}
 */
export function getList() {
  return request({
    url: service + '/findAll',
  })
}
/**
 * 删除
 * @param {import('@/utils/http').Id} id
 */
export function remove(id) {
  return request({
    url: service + `/${id}`,
    method: 'delete',
  })
}
/**
 * 添加
 * @param {Partial<import('./models').Robot>} data
 */
export function save(data) {
  return request({
    url: service + '/saveOrUpdate',
    method: 'post',
    data,
  })
}
/**
 * 编辑
 * @param {import('./models').Robot} data
 */
export function update(data) {
  return request({
    url: service + `/update/${data.id}`,
    method: 'PUT',
    data,
  })
}

// ---- 机器人消息 ------

export const appMsg = {
  /**
   * 获取历史消息列表
   * @param {import('./models').HistoryQuery & { robotId: import('@/utils/http').Id }} params
   * @returns {Promise<import('@/utils/http').ApiResponse<import('./models').Message[]>>}
   */
  getList(params) {
    return request({
      url: service + '/findRobotSubAll/' + params.robotId,
      params: { ...params, page: params.pageNum, size: params.pageSize },
    })
  },

  /** @param {import('./models').Message} data */
  add(data) {
    return request({
      url: service + '/sendRobotMsg',
      method: 'post',
      data,
    })
  },
}
