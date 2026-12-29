import request from '@/utils/request'
import type { Id, Query } from '@/utils/http'
const service = window.sysConfig.services.wecom
const weChat = window.sysConfig.services.weChat

export function upload(data: FormData) {
  return request<string>({
    url: '/file/openUpload',
    method: 'POST',
    data,
  })
}

// 当前 ResponseResult(String) 写入 data，旧站点将成功地址放在 msg。
function responseAddress(result: { code: number; data?: string; msg?: string }) {
  if (result.code !== 200) return ''
  const value = result.data ?? result.msg
  return typeof value === 'string' ? value.trim() : ''
}

export function uploadLocation(result: { code: number; data?: string; msg?: string }) {
  const address = responseAddress(result)
  if (!address) throw new Error('上传失败，请稍后再试')
  return address
}

export async function weComAuthorizationUrl() {
  const address = responseAddress(await getWcRedirect())
  const error = '无效的企业微信授权地址'
  if (!URL.canParse(address)) throw new Error(error)
  const url = new URL(address)
  if (url.origin !== 'https://open.weixin.qq.com' || url.pathname !== '/connect/oauth2/authorize'
      || url.username || url.password) throw new Error(error)
  return url.href
}

// 仅旧版托管站点提供此接口和配套的解密组件。常规上传使用 /file/openUpload。
export async function getCosConfig(params: Query, decoder?: (value: string) => string) {
  const legacy = 'decryptAES' in window ? window.decryptAES : undefined
  const decode = decoder ?? legacy
  if (typeof decode !== 'function') throw new Error('缺少文件服务器配置解密组件')
  const result = await request<Record<string, string>>({ url: '/file/get/config', params })
  if (result.code !== 200 || !result.data) throw new Error('文件服务器配置读取失败')
  const entries = Object.entries(result.data).map(([key, value]) => {
    if (typeof value !== 'string') throw new Error('文件服务器配置格式错误')
    const decoded: unknown = decode(value)
    if (typeof decoded !== 'string') throw new Error('文件服务器配置解密失败')
    return [key, decoded] as const
  })
  return Object.fromEntries(entries)
}

// 获取临时素材media_id
export function getMaterialMediaId(params: { url: string; type: string; name?: string }) {
  return request<{ mediaId: string }>({
    url: '/iYqueSys/uploadMediaId',
    params,
  })
}

/**
 * 获取应用的jsapi_ticket
 * @param {*} url 页面url
 */
export function getAgentTicket(url: string) {
  return request<WeChatSignature>({
    url: '/iYqueSys/getAgentTicket',
    params: {
      url,
    },
  })
}

export function getWxTicket(data: string) {
  return request<WeChatSignature>({
    url: weChat + '/ticket/getWxTicket',
    params: {
      url: data,
    },
  })
}

// /**
//  * 获取企业的jsapi_ticket
//  * @param {*} url 页面url
//  */
// export function getAppTicket(url) {
//   return request({
//     url: service + '/ticket/getAppTicket',
//     params: {
//       url,
//       appType: 1,
//     },
//   })
// }

/**
 * 企业微信端登录 / 获取token接口
 * @param {*} authCode
 */
export function login(authCode: string) {
  return request<{ token: string }>({
    url: '/iYqueSys/weComLogin',
    method: 'get',
    params: {
      authCode,
    },
  })
}

/**
 * 企微端获取登录用户信息
 */
export function getUserInfo() {
  return request<{ agentId: string; corpId: string }>({
    url: '/iYqueSys/getBaseInfo',
  })
}

/**
 * 获取微信授权链接
 * @param {*} redirectUrl 回调跳转地址
 * @returns
 */
export function getWxRedirect(redirectUrl = location.href) {
  return request<string>({
    url: '/auth/wxRedirect',
    method: 'get',
    params: {
      redirectUrl,
    },
  })
}

/**
 * 获取企业授权链接
 * @param {*} redirectUrl 回调跳转地址
 * @returns
 */
export function getWcRedirect(redirectUrl = location.href) {
  return request<string>({
    url: '/iYqueSys/weComRedirect',
    method: 'get',
    params: {
      redirectUrl,
    },
  })
}

/**
 * 微信获取token接口
 * @param {*} code 是 code码 必填
 * @param {*} openId 否 微信用户ID 非必填
 * @returns
 */
export function wxLogin(code: string, openId?: string) {
  return request<{ access_token: string }>({
    url: '/auth/wxLogin',
    method: 'get',
    params: {
      code,
      openId,
    },
  })
}

/**
 * 获取微信授权用户信息
 * @param {*} openId
 */
export function getWechatUserInfo() {
  return request<{ openId: string; unionId: string; avatar: string; nickName: string }>({
    url: `/system/user/getWxInfo`,
  })
}

/**
 * 行政区划
 * @param {*} param
 {
  id,integer,false,,区域ID,
parentId,integer,false,,父ID,
name,string,false,,区域名称,
ePrefix,string,false,,拼音首字母,
 }
 * @returns
 */
export function getAreaList(params: { id?: Id; parentId?: Id; name?: string; ePrefix?: string }) {
  return request({
    url: `/system/area/list`,
    params,
  })
}

// 获取商机阶段
export function getStageList() {
  return request({
    url: service + '/strackStage/findWeStrackStage',
  })
}

// 获取员工列表
export function getStaffAll(params: Query) {
  return request({
    url: '/system/user/listAll',
    params,
  })
}
// 获取部门列表-客户画像
export function getDeptList(params: Query) {
  return request({
    url: '/system/dept/list',
    params,
  })
}

// 获取员工列表-客户画像
export function getUserList(params: Query) {
  return request({
    url: '/system/user/list',
    params,
  })
}
