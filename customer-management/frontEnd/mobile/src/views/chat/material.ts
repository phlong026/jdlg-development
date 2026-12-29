import { reactive, ref } from 'vue'
import { closeToast, showDialog, showImagePreview, showLoadingToast, showToast } from 'vant'
import { getList as getCategories, type Category } from '@/api/category'
import { getMaterialMediaId } from '@/api/common'
import { fileUrlBase } from '@/utils/index'
import type { Query } from '@/utils/http'
import type { Material } from './api'

const mediaKinds: Record<string, string> = { '0': 'image', '4': 'text', '9': 'link' }

// 单条素材使用 tab 类型，组合话术使用每一条自身的类型。企微将图文称为 news。
export async function messageFor(data: Material, mediaType?: string) {
  const kind = mediaType ? mediaKinds[mediaType] ?? data.msgtype : data.msgtype
  if (kind === 'image') {
    const { data: image } = await getMaterialMediaId({
      url: fileUrlBase(data.image?.picUrl),
      type: 'image',
      name: data.title,
    })
    if (!image?.mediaId) throw new Error('获取素材id失败')
    return { msgtype: 'image', image: { mediaid: image.mediaId } }
  }
  if (kind === 'link' || kind === 'news') {
    return {
      msgtype: 'news',
      news: {
        link: data.link?.url || ' ',
        title: data.title || ' ',
        desc: data.link?.desc || ' ',
        imgUrl: fileUrlBase(data.link?.picUrl),
      },
    }
  }
  return { msgtype: kind, [kind]: data[data.msgtype] }
}

export async function sendMaterial(data: Material, mediaType?: string) {
  showLoadingToast({ message: '正在发送...', duration: 0, forbidClick: true })
  try {
    const ww = window.ww
    if (!ww?.getContext || !ww.sendChatMessage) {
      showToast('请在企业微信中打开')
      return
    }
    const context = await ww.getContext()
    if (context.errMsg !== 'getContext:ok') {
      showDialog({ message: '进入失败：' + JSON.stringify(context) })
      return
    }
    if (!['single_chat_tools', 'group_chat_tools', 'normal'].includes(context.entry)) {
      showToast('入口错误：' + context.entry)
      return
    }
    const result = await ww.sendChatMessage(await messageFor(data, mediaType))
    if (!['sendChatMessage:cancel', 'sendChatMessage:ok'].includes(result.errMsg)) {
      showDialog({ message: '发送失败：' + JSON.stringify(result) })
    }
  } catch (error) {
    showDialog({ message: error instanceof Error ? error.message : '发送失败，请稍后再试' })
  } finally {
    closeToast()
  }
}

export function useMaterials(mediaType: string, combined: boolean) {
  const prsl = ref<{ getList(page: number): void }>()
  const query = reactive<Query>({})
  if (!combined) query.msgtype = mediaKinds[mediaType]
  const groupList = ref<Category[]>([])
  const groupIndex = ref(0)

  function getListCategory() {
    return getCategories(mediaType).then(({ data }) => {
      groupList.value = [{ name: '全部' }, ...(data ?? [])]
      groupIndex.value = 0
    })
  }
  getListCategory()

  function search(pageNum: number, keyword?: string) {
    if (keyword) query.title = keyword
    else delete query.title
    prsl.value?.getList(pageNum)
  }

  function switchGroup(index: number, group: Category) {
    groupIndex.value = index
    query.categoryId = group.id
    search(1)
  }

  function showPopup(item: Material) {
    if (item.image?.picUrl) {
      showImagePreview({ images: [fileUrlBase(item.image.picUrl)], closeable: true })
    } else {
      showDialog({ title: item.title, message: item.text?.content || item.link?.desc || item.title || '' })
    }
  }

  function send(item: Material) {
    return sendMaterial(item, combined ? undefined : mediaType)
  }

  return { prsl, query, groupList, groupIndex, getListCategory, switchGroup, search, send, showPopup }
}
