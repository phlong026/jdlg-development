import request from '@/utils/request'
const service = '/agent'

// 应用管理
/**
 * 列表
 * @returns {Promise<import('@/utils/http').ApiResponse<import('../models').Agent[]>>}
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
 * @param {Partial<import('../models').AgentRow>} data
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
 * @param {import('../models').AgentRow} data
 */
export function update(data) {
  return request({
    url: service + `/update/${data.id}`,
    method: 'PUT',
    data,
  })
}
/**
 * 同步应用信息
 * @param {import('@/utils/http').Id} id
 */
export function sync(id) {
  return request({
    url: service + `/synchAgent/${id}`,
    method: 'get',
  })
}

// ---- 机器人消息 ------

export const appMsg = {
  /**
   * 获取历史消息列表
   * @param {import('../models').HistoryQuery & { agentId: import('@/utils/http').Id }} params
   * @returns {Promise<import('@/utils/http').ApiResponse<import('../models').Message[]>>}
   */
  getList(params) {
    return request({
      url: service + '/findAgentSubAll/' + params.agentId,
      params: { ...params, page: params.pageNum, size: params.pageSize },
    })
  },

  /** @param {import('../models').Message & { agentSub: import('../models').Message[] }} data */
  add(data) {
    return request({
      url: service + '/sendAgentMsg',
      method: 'post',
      data,
    })
  },
}
