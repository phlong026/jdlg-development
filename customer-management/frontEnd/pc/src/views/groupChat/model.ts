export type Chat = {
  msgId: string
  chatId: string
  chatName: string
  ownerName: string
  tagIds?: string
  tagNames?: string[]
}
export type GroupTag = { id: string; name: string }
export type GroupUpdate = { externalUserid: string; chatId: string; tagIds: string[] }
