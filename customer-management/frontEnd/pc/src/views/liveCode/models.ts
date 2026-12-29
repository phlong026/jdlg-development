import type { Id } from '@/utils/http'
import type WelcomeForm from '@/components/WelcomeForm.vue'

type Welcome = Awaited<ReturnType<InstanceType<typeof WelcomeForm>['submit']>>
type Named = { id: string; name: string }
export type CodeRow = Partial<Welcome> & {
  id: Id
  configId?: string
  codeName: string
  codeUrl?: string
  skipVerify?: boolean | number
  isExclusive?: boolean
  tagId?: string
  tagName?: string
  userId?: string
  userName?: string
  remarkType?: number | null
  logoUrl?: string | null
}
export type CodeForm = Partial<CodeRow> & { tags: Named[]; users: Named[] }
export type PeriodList = Welcome['periodAnnexLists']
export type Option = { key: string; val: string }
export type DateRange = [Date, Date] | null
export type CountQuery = { codeId: Id | null; time: DateRange }
export type CodeQuery = { codeName: string; userName: string; dateRange: DateRange }
export type Totals = {
  addCustomerNumber: number
  lostCustomerNumber: number
  delCustomerNumber: number
  netGrowthCustomerNumber: number
  tdAddCustomerNumber: number
  tdLostCustomerNumber: number
  tddelCustomerNumber: number
  tdNetGrowthCustomerNumber: number
}
export type Trend = { xdata: string[]; series: number[][] }
export type Customer = {
  externalName: string
  followUserName: string
  createTime: string
  chatStatus: number
}
export type CustomerPage = { customerList: Customer[]; nextCursor?: string }
export type CustomerQuery = { customerName?: string; followUser?: string; startDate?: string; endDate?: string }
export type CustomerRequest = CustomerQuery & { linkId: string; limit: number; cursor?: string }

export function codeForm(row: Partial<CodeRow>): CodeForm {
  function named(ids?: string, names?: string) {
    if (!ids || !names) return []
    const labels = names.split(',')
    return ids.split(',').map((id, i) => ({ id, name: labels[i] }))
  }
  return {
    ...row,
    tags: named(row.tagId, row.tagName),
    users: named(row.userId, row.userName),
  }
}

// 只有 301 由选择框展示授权提示，其他错误继续交给调用者。
export function authorizationTip(error: unknown) {
  if (error && typeof error === 'object' && 'response' in error) {
    const response = error.response
    if (response && typeof response === 'object' && 'data' in response) {
      const data = response.data
      if (data && typeof data === 'object' && 'code' in data && data.code === 301 &&
          'msg' in data && typeof data.msg === 'string') return data.msg
    }
  }
  throw error
}
