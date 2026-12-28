import request from '@/utils/request'
import type { Id, Query } from '@/utils/http'
const { get, post } = request
const serve = '/iYqueComplaint'

export interface ComplaintSubType {
  subCode: number
  value: string
}
export interface ComplaintType {
  code: number
  value: string
  subTypes?: ComplaintSubType[]
}
export interface ComplaintDraft {
  complainUserPhone: string
  complainUserContent?: string
  complainAnnexList?: { url: string }[]
}
export interface Complaint {
  id: Id
  complainUserPhone: string
  complainTypeContent: string
  complainTime: string
  complainUserContent?: string
  complainAnnexList?: Attachment[]
  handleState: 1 | 2
  handleUserName?: string
  handleTime?: string
  handleContent?: string
}
export interface HandlingDraft {
  handleContent: string
  complainAnnexList?: { url: string }[]
}

export function handlingPayload(id: Id, draft: HandlingDraft) {
  return {
    id,
    handleContent: draft.handleContent,
    complainAnnexList: draft.complainAnnexList?.map(({ url }) => ({ annexType: 2, annexUrl: url })),
  }
}

interface Attachment {
  annexUrl: string
  annexType?: number
}

export function complaintPayload(draft: ComplaintDraft, type: ComplaintType, subType?: ComplaintSubType) {
  return {
    ...draft,
    complainAnnexList: draft.complainAnnexList?.map(({ url }) => ({ annexUrl: url })),
    complainType: subType?.subCode ?? type.code,
  }
}

/**
 * 列表
 * @param {*} data
   {
    page:
    size:
    handleState:1  处理状态(1:未处理;2:已处理)
   }
 */
export function getList(data: Query) {
  return get(`${serve}/findComplaintByPage`, data)
}

export const getDetail = (id: Id) => get<Complaint>(`${serve}/findIYQueComplainById/${id}`)

/**
 * 处理投诉意见
 * @param {*} data
{
    "id": "string",
    "handleContent": "string",
    "complainAnnexList": [
        {
            "annexUrl": "附件地址"
        }
    ]
}
 * @returns
 */
export function handleComplaint(data: { id: Id; handleContent: string; complainAnnexList?: Attachment[] }) {
  return post(`${serve}/handleComplaint`, data)
}

export function addComplaint(data: ReturnType<typeof complaintPayload>) {
  return post(`${serve}/addComplaint`, data)
}

// 获取投诉类型列表
export function findComplaint() {
  return get<ComplaintType[]>(`${serve}/findComplaint`)
}
