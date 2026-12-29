import type { dictMsgType } from '@/utils/index'
import type { Params } from '@/utils/http'

export type MessageType = keyof typeof dictMsgType
export type Attachment = { msgtype: MessageType } & Partial<Record<MessageType, Params>>
export type AttachmentEditor = { submit(): Promise<Params | false> }
export type Editors = (AttachmentEditor | null)[]

function isEditor(instance: unknown): instance is AttachmentEditor {
  return !!instance && typeof instance === 'object' &&
    'submit' in instance && typeof instance.submit === 'function'
}

// v-for 中模板引用的数组顺序不保证与数据一致，按附件位置登记和移除。
export function registerEditor(editors: Editors, index: number, instance: unknown) {
  editors[index] = isEditor(instance) ? instance : null
}

export async function validateAttachments(items: Attachment[] = [], editors: Editors = []) {
  const results = await Promise.all(items.map(async (item, index) => {
    const content = await editors[index]?.submit()
    if (!content) return false
    item[item.msgtype] = { ...item[item.msgtype], ...content }
    return true
  }))
  return results.every(Boolean)
}

export function scrollToAttachment(el: (HTMLElement & { scrollIntoViewIfNeeded?(center: boolean): void }) | null) {
  if (el?.scrollIntoViewIfNeeded) el.scrollIntoViewIfNeeded(false)
  else el?.scrollIntoView({ behavior: 'smooth', block: 'end' })
}
