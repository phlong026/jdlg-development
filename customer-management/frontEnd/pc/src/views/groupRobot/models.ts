import type { ApiResponse, Id } from '@/utils/http'

export type Robot = { id: Id; title: string; webHookUrl: string }
export type Agent = {
  id: Id
  agentId: Id
  name: string
  description?: string
  logoUrl?: string
  secret?: string
  allowPartyName?: string
  allowUserinfoName?: string
}
export type AgentRow = Omit<Agent, 'allowPartyName' | 'allowUserinfoName'> & {
  allowPartyName: string[]
  allowUserinfoName: string[]
}

// 部分历史机器人接口仍返回 rows 和 total，当前控制器返回 data 和 count。
type RobotResponse<T> = ApiResponse<T[]> | { rows: T[]; total: number }
export function robotPage<T>(response: RobotResponse<T>) {
  if ('rows' in response) return { list: response.rows, total: Number(response.total) }
  return { list: response.data ?? [], total: Number(response.total ?? response.count ?? 0) }
}

export type HistoryQuery = { pageNum: number; pageSize: number }

export type Recipient = {
  userId: string
  name: string
  isParty?: boolean
  userDepts?: { deptId: string }[]
}
type MessageBody = {
  text?: { content?: string }
  image?: { picUrl?: string }
  link?: { url?: string; title?: string; desc?: string; picUrl?: string }
  video?: { fileUrl?: string }
  file?: { fileUrl?: string }
  news?: { title?: string; url?: string }
}
export type MessageKind = keyof MessageBody
type MessageContent = MessageBody & { msgType?: MessageKind }
type Template = {
  msgType?: MessageKind
  content?: string
  picUrl?: string
  title?: string
  desc?: string
  linkUrl?: string
}
export type Message = MessageContent & {
  id?: Id
  robotId?: Id
  agentId?: Id
  agentName?: string
  msgTitle?: string
  fileUrl?: string
  toUser?: string | string[]
  toUserName?: string | string[]
  toParty?: string | string[]
  toPartyName?: string | string[]
  users?: Recipient[]
  scopeType?: number
  sendType?: number
  sendTime?: string
  status?: number
  promotionEntity?: unknown
  weMessageTemplate?: Template
  robotSubList?: MessageContent[]
}
export type MessageForm = Message & {
  toUser: string[]
  toUserName: string[]
  toParty: string[]
  toPartyName: string[]
  weMessageTemplate: Template
}

function splitList(value?: string | string[]) {
  return typeof value === 'string' ? (value ? value.split(',') : []) : [...(value ?? [])]
}

export function messageForm(input: Message): MessageForm {
  const data = { ...input.robotSubList?.[0], ...input }
  const form: MessageForm = {
    scopeType: 1, sendType: 1, ...data,
    weMessageTemplate: { msgType: 'text', ...data.weMessageTemplate },
    toUser: splitList(data.toUser),
    toUserName: splitList(data.toUserName),
    toParty: splitList(data.toParty),
    toPartyName: splitList(data.toPartyName),
  }
  if (form.msgType) form[form.msgType] ??= {}
  return form
}
