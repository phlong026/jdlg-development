import { nextTick, ref } from 'vue'
import { dictMaterialType } from '@/utils/dictionary'
import type { Id } from '@/utils/http'
import type { Material } from './commonMaterial/api'

export type MaterialRow = Material & { id: Id }
export type UndoSelection = (row: MaterialRow) => void
type RequestTable = InstanceType<typeof import('@/components/RequestChartTable.vue').default>

export function materialType(type: string) {
  const match = Object.values(dictMaterialType).find(item => item.type === type || item.msgtype === type)
  if (!match) throw new Error('不支持的素材类型')
  return match
}

export function useCategoryQuery(msgtype?: string) {
  const query = ref<{ categoryId?: Id; msgtype?: string }>(msgtype ? { msgtype } : {})
  const rctRef = ref<RequestTable>()
  async function changeCategory(data: { id: Id }) {
    query.value.categoryId = data.id
    // 等待表格接收新分组，避免发出上一次分组的请求。
    await nextTick()
    return rctRef.value?.getList(1)
  }
  return { query, rctRef, changeCategory }
}
