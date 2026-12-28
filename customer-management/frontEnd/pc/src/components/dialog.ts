import type { Ref } from 'vue'
import type { FormInstance } from 'element-plus'
import type { ApiResponse, Id, Params } from '@/utils/http'

export type Dialog = InstanceType<typeof import('./base/BaDialog.vue').default>
export interface DialogState {
  visible: Ref<boolean>
  loading: Ref<boolean>
}
export interface DialogSubmit<T> extends DialogState {
  form: Ref<T>
}
export interface Selection<T> extends DialogState {
  selected: T[]
}
export type SubmitForm = (save: () => Promise<unknown>, onSuccess: () => void) => void
export type FormControl = { formRef: FormInstance }
export type SaveForm = (form: Params) => Promise<ApiResponse>
export interface TableActions {
  getList(): void
  apiConfirm(action: (id: Id) => Promise<unknown>, id: Id): Promise<unknown>
}
export interface GroupRow {
  chatId: string
  chatName: string
  owner: string
}
