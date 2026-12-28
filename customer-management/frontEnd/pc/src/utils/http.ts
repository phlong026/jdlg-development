import type { AxiosRequestConfig } from 'axios'

export type Id = number | string
export type Ids = Id | readonly Id[]
// 表格动态合并分页、筛选和各页面自身的搜索字段。
export type Params = Record<string, unknown>

export interface ApiResponse<T = unknown> {
  code: number
  msg: string
  data: T
  count?: number | string
  total?: number
}

type Send = <T = unknown>(url: string, data?: object, config?: AxiosRequestConfig) => Promise<ApiResponse<T>>

// request.js 的响应拦截器已取出 res.data，get 和 del 的第二个参数直接是查询条件。
export interface ApiClient {
  <T = unknown>(config: AxiosRequestConfig): Promise<ApiResponse<T>>
  get(url: string, params: object | undefined, config: { responseType: 'blob' }): Promise<Blob>
  get<T = unknown>(url: string, params?: object, config?: AxiosRequestConfig): Promise<ApiResponse<T>>
  post<T = unknown>(url: string, data?: object | null, config?: AxiosRequestConfig): Promise<ApiResponse<T>>
  put: Send
  del: Send
  delt: Send
}
