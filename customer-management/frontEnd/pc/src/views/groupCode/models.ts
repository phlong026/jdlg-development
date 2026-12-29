import type { Id } from '@/utils/http'
import type { GroupRow } from '@/components/dialog'

export type ChatCode = {
  id: Id
  chatCodeName: string
  chatCodeUrl?: string
  chatIds?: string
  yqueChatList?: GroupRow[]
  remark?: string
  autoCreateRoom?: number
  roomBaseName?: string
  roomBaseId?: number
}
