// @ts-check
import axios, { AxiosError } from 'axios'
import { ElNotification as Notification, ElMessageBox as MessageBox, ElMessage as Message } from 'element-plus'
import stores from '@/stores'
import { getToken } from '@/utils/auth'

// 创建axios实例
/** @returns {import('./http').ApiClient} */
function requestFactory(getway = '') {
  const service = axios.create({
    // axios中请求配置有baseURL选项，表示请求URL公共部分
    baseURL: (process.env.NODE_ENV === 'development' ? '/api' : window.sysConfig.BASE_API) + getway,
    // 超时
    timeout: 100000,
  })

  // request拦截器
  service.interceptors.request.use(
    (config) => {
      if (getToken()) {
        Object.assign(config.headers, window.sysConfig.headers) // 让每个请求携带自定义token 请根据实际情况自行修改
      }
      return config
    },
    (error) => Promise.reject(error),
  )

  // 已有的无状态码列表与文件下载仍返回原始数据。明确的失败码必须阻断保存成功回调。
  service.interceptors.response.use(
    (res) => {
      const data = res.data
      const code = data != null && typeof data === 'object' && 'code' in data ? data.code : 200
      if (code === 200 && data != null) return data

      const message = data?.msg || '请求失败'
      if (code === 401) {
        const store = stores()
        MessageBox.confirm('登录状态已过期，请重新登录', '系统提示', {
          confirmButtonText: '重新登录',
          cancelButtonText: '取消',
          type: 'warning',
        }).then(() => store.LogOut()).catch((reason) => {
          if (reason !== 'cancel' && reason !== 'close') Message.error('重新登录失败，请刷新页面')
        })
      } else if (code === 301) {
        $sdk.msgError(message)
      } else {
        Notification.error({ title: message })
      }
      return Promise.reject(new AxiosError(message, String(code), res.config, res.request, res))
    },
    (error) => {
      Message.error({
        message: `${error?.message || '请求失败'}:${error?.config?.url || ''}`,
        duration: 5 * 1000,
      })
      return Promise.reject(error)
    },
  )

  /**
   * @template T
   * @param {string} url
   * @param {object} [params]
   * @param {import('axios').AxiosRequestConfig} [config]
   * @returns {Promise<import('./http').ApiResponse<T> | Blob>}
   */
  const get = (url, params, config = {}) => service({ url, params, ...config })

  /** @type {import('./http').ApiClient['del']} */
  const remove = (url, params, config = {}) => service.delete(url, { params, ...config })
  return Object.assign(service, { get, del: remove, delt: remove })
}

export default requestFactory()
