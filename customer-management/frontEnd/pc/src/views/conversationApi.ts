import request from '@/utils/request'
import type { Id, Ids } from '@/utils/http'

export type AuditType = 1 | 2 | 3 | 4
export type DateRange = [Date, Date]
type Paging = { page: number; size: number }
type Criteria = { time: DateRange | null } | { startTime: string | null; endTime: string | null }
export type ContactQuery = Paging & {
  fromName: string | null
  acceptName: string | null
  acceptType: 1 | 2
}
export type AnalysisQuery = Paging & {
  warning: boolean | null
  employeeName: string | null
  customerName: string | null
  msgAuditType: AuditType
}
export type RuleQuery = Paging & { ruleStatus: boolean | null; ruleType: AuditType }
export type RuleDraft = { id?: Id | null; ruleContent: string }
export type Rule = RuleDraft & { id: Id; ruleStatus: boolean; defaultRule: boolean }
export type Message = { msgId: Id; fromName: string; acceptName: string; content: string; msgTime: string }
export type Analysis = { id: Id; employeeName: string; customerName: string; warning: boolean; msg: string }
type TimeQuery = { msgAuditType: AuditType; startTime: string; endTime: string }

const { get, post, delt } = request
export const getList = (data: ContactQuery & Criteria) => get<Message[]>('/msg/findMsgAuditByPage', data)
export const findAiAnalysisMsgAudits = (data: AnalysisQuery & Criteria) => get<Analysis[]>('/msg/findAiAnalysisMsgAudits', data)
export const findIYqueMsgRules = (data: RuleQuery) => get<Rule[]>('/msg/findIYqueMsgRules', data)
export const saveOrUpdateMsgRule = (data: RuleDraft & { ruleType: AuditType }) => post('/msg/saveOrUpdateMsgRule', data)
export const synchMsg = () => get('/msg/synchMsg')
export const buildAISessionWarning = (data?: TimeQuery) => get('/msg/buildAISessionWarning', data)
export const aiIntentionAssay = (data?: TimeQuery) => get('/msg/aiIntentionAssay', data)
export const del = (ids: Ids) => delt('/msg/' + ids)
export const batchStartOrStop = (ids: Ids) => post('/msg/' + ids)
