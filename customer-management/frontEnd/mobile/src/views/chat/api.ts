import { getWechatUserInfo } from '@/api/common'
import request from '@/utils/request'
import type { Id, Ids, Query } from '@/utils/http'
const { get, post, del: _del } = request

const service = '/material'

export interface Material extends Record<string, unknown> {
  id?: Id
  title?: string
  categoryId?: Id
  msgtype: string
  image?: { picUrl: string }
  text?: { content: string }
  link?: { title: string; url: string; desc?: string; picUrl?: string }
  annexContent?: string
}

/** 列表
 * @param {*} params
tplName,string,true,,false,模版名称
status,string,true,,false,状态(1:启用；0:停用)
 */
export const getList = (data: Query) => get<Material[]>(`${service}/findAll`, data)

export interface MaterialDetail {
  id?: string
  mediaType: string
  materialName?: string
  materialUrl: string
  coverUrl?: string
  content?: string
  resourceType?: string
}

// 沿用已鉴权的素材查询。旧服务若忽略编号，拒绝误用其它记录。
export async function getDetail(id: Id) {
  if (!/^[1-9][0-9]*$/.test(String(id))) throw new Error('缺少有效素材编号')
  const result = await getList({ id, pageNum: 1, pageSize: 1 })
  if (result.code !== 200 || !Array.isArray(result.data) || result.data.length !== 1 ||
    String(result.data[0]?.id) !== String(id) || (result.count != null && result.count !== 1)) {
    throw new Error('未找到对应素材')
  }
  return { ...result, data: result.data[0] }
}

export async function findMaterial(id: Id): Promise<MaterialDetail> {
  const { data } = await getDetail(id)
  const base = { id: String(id), materialName: data.title, resourceType: data.msgtype }
  if (data.msgtype === 'image' && data.image?.picUrl) {
    return { ...base, mediaType: '5', materialUrl: data.image.picUrl }
  }
  if (data.msgtype === 'link' && data.link) {
    return { ...base, mediaType: '9', content: data.link.desc, coverUrl: data.link.picUrl, materialUrl: data.link.url }
  }
  if (data.msgtype === 'text' && data.text) {
    return { ...base, mediaType: '9', content: data.text.content, materialUrl: '' }
  }
  throw new Error('无效的素材内容')
}

// 不能用缓存中的用户信息为另一个会话上报查阅记录。
export async function verifyReader(openId: string) {
  if (!openId) throw new Error('缺少微信用户身份')
  const result = await getWechatUserInfo()
  if (result.code !== 200 || result.data?.openId !== openId) throw new Error('微信用户身份不一致')
}

/** 添加更新 */
export const save = (data: Material) => post(`${service}/saveOrUpdate`, data)

/** 删除
 * @param {*} ids
 */
export const del = (ids: Ids) => _del(`${service}/${ids}`)
