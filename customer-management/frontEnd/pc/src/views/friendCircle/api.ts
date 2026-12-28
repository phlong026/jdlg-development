import request from '@/utils/request'
import type { Attachment } from '@/components/attachments'
import type { Params } from '@/utils/http'

export interface FriendCircle {
  id: string
  name: string
  content: string
  annexLists: Attachment[]
}

// 朋友圈列表
export function getFriendCircleList(params: Params) {
  return request<FriendCircle[]>({
    url: '/iYqueSys/friendCircle/list',
    method: 'get',
    params
  })
}

// 新增朋友圈
export function createFriendCircle(data: FriendCircle) {
  return request({
    url: '/iYqueSys/friendCircle/create',
    method: 'post',
    data
  })
}

// 获取朋友圈详情
export function getFriendCircleDetail(id: string) {
  return request<FriendCircle>({
    url: `/iYqueSys/friendCircle/detail/${id}`,
    method: 'get'
  })
}

// 删除朋友圈
export function deleteFriendCircle(id: string) {
  return request({
    url: `/iYqueSys/friendCircle/${id}`,
    method: 'delete'
  })
}

// 更新朋友圈
export function updateFriendCircle(data: FriendCircle) {
  return request({
    url: '/iYqueSys/friendCircle/update',
    method: 'put',
    data
  })
}

// AI生成朋友圈内容
export function aiGenerateFriendCircle(prompt: string, modelName?: string) {
  return request<string>({
    url: '/iYqueSys/friendCircle/ai/generate',
    method: 'get',
    params: { prompt, modelName }
  })
}
