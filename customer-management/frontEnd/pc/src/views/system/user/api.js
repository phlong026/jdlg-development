import request from '@/utils/request'
import { praseStrEmpty } from '@/utils/common'
const service = '/system'

// 获取路由
export const getRouters = () => {
  return request({
    url: service + '/user/getRouters',
    method: 'get',
  })
}

// 查询用户列表
/** @param {import('@/utils/http').Params} query */
export function listUser(query) {
  return request({
    url: service + '/user/list',
    method: 'get',
    params: query,
  })
}

// 查询用户详细
/** @param {import('@/utils/http').Id} userId */
export function getUser(userId) {
  return request({
    url: service + '/user/' + praseStrEmpty(userId),
    method: 'get',
  })
}

// 新增用户
/** @param {import('@/utils/http').Params} data */
export function addUser(data) {
  return request({
    url: service + '/user',
    method: 'post',
    data: data,
  })
}

// 修改用户
/** @param {import('@/utils/http').Params} data */
export function updateUser(data) {
  return request({
    url: service + '/user',
    method: 'put',
    data: data,
  })
}

// 删除用户
/** @param {import('@/utils/http').Ids} userId */
export function delUser(userId) {
  return request({
    url: service + '/user/' + userId,
    method: 'delete',
  })
}

// 导出用户
/** @param {import('@/utils/http').Params} query */
export function exportUser(query) {
  return request({
    url: service + '/user/export',
    method: 'get',
    params: query,
  })
}

// 用户密码重置
/**
 * @param {import('@/utils/http').Id} userId
 * @param {string} password
 */
export function resetUserPwd(userId, password) {
  const data = {
    userId,
    password,
  }
  return request({
    url: service + '/user/resetPwd',
    method: 'put',
    data: data,
  })
}

// 用户状态修改
/**
 * @param {import('@/utils/http').Id} userId
 * @param {string | number} status
 */
export function changeUserStatus(userId, status) {
  const data = {
    userId,
    status,
  }
  return request({
    url: service + '/user/changeStatus',
    method: 'put',
    data: data,
  })
}

// 查询用户个人信息
export function getUserProfile() {
  return request({
    url: service + '/user/profile',
    method: 'get',
  })
}

// 修改用户个人信息
/** @param {import('@/utils/http').Params} data */
export function updateUserProfile(data) {
  return request({
    url: service + '/user/profile',
    method: 'put',
    data: data,
  })
}

// 用户密码重置
/**
 * @param {string} oldPassword
 * @param {string} newPassword
 */
export function updateUserPwd(oldPassword, newPassword) {
  const data = {
    oldPassword,
    newPassword,
  }
  return request({
    url: service + '/user/profile/updatePwd',
    method: 'put',
    params: data,
  })
}

// 用户头像上传
/** @param {FormData} data */
export function uploadAvatar(data) {
  return request({
    url: service + '/user/profile/avatar',
    method: 'post',
    data: data,
  })
}

// 下载用户导入模板
export function importTemplate() {
  return request({
    url: service + '/user/importTemplate',
    method: 'get',
  })
}
