import type { AxiosInstance, AxiosRequestConfig } from 'axios'

export type Id = string | number
export type Ids = Id | readonly Id[]
export type Query = Record<string, Id | boolean | null | undefined | readonly Id[]>

interface Result<T> {
  code: number
  msg: string
  data: T
  total?: number
  count?: number
}
type Config = AxiosRequestConfig<unknown>

// 拦截器返回业务响应体。保留可调用的 Axios 实例，以及历史的 get(url, params, config) 约定。
interface Client {
  <T = unknown>(config: Config): Promise<Result<T>>
  get<T = unknown>(url: string, params?: Query, config?: Config): Promise<Result<T>>
  post<T = unknown>(url: string, data?: object, config?: Config): Promise<Result<T>>
  put<T = unknown>(url: string, data?: object, config?: Config): Promise<Result<T>>
  del<T = unknown>(url: string, params?: Query, config?: Config): Promise<Result<T>>
}

export function bindApi(service: AxiosInstance): Client {
  const { post, put, delete: remove } = service
  return Object.assign(service, {
    get<T>(url: string, params?: Query, config: Config = {}) {
      return service<unknown, Result<T>>({ url, params, ...config })
    },
    post<T>(url: string, data?: object, config: Config = {}) {
      return post<unknown, Result<T>>(url, data, config)
    },
    put<T>(url: string, data?: object, config: Config = {}) {
      return put<unknown, Result<T>>(url, data, config)
    },
    del<T>(url: string, params?: Query, config: Config = {}) {
      return remove<unknown, Result<T>>(url, { params, ...config })
    },
  })
}
