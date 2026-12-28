import { bindApi } from './http'
import axios from 'axios'
import qs from 'qs'
import { showConfirmDialog, showDialog, closeToast } from 'vant'
// sessionStorage.setItem(
//   'token',
//   'REPLACE_WITH_LOCAL_ACCESS_TOKEN'
// )
function requestFactory(getway = '') {
  const service = axios.create({
    baseURL: (import.meta.env.DEV ? '/api' : window.sysConfig.BASE_API) + getway,
    timeout: 50000,
    paramsSerializer: (params) => qs.stringify(params, { arrayFormat: 'brackets' }),
  })

  // 请求拦截
  service.interceptors.request.use(
    (config) => {
      config.headers.set('Authorization', 'Bearer ' + sessionStorage.token, true)
      return config
    },
    (error) => {
      return Promise.reject(error)
    },
  )
  // 响应拦截
  service.interceptors.response.use(
    (res) => {
      // console.log('res: ' + res)
      const { data, status } = res
      // code 200:成功，-1/其它:错误
      if (status === 200 && data.code === 200) {
        return data
      } else if (data.code === 401) {
        closeToast()
        showConfirmDialog({
          title: '提示',
          message: '登录状态已过期，您可以继续留在该页面，或者重新登录',
          theme: 'round-button',
        }).then(() => {
          sessionStorage.clear()
          location.reload()
        })
      } else if (data.code == 501) {
        // 红包领取相关错误
        return data
      }
      // else if ([-10002, -10003].includes(data.code)) {
      //   // 用户信息不存在
      //   location.replace('/#/task/state')
      //   location.reload()
      //   return new Promise(() => {})
      // }
      else {
        closeToast()
        if (import.meta.env.DEV || location.href.includes('show.iyque.cn')) {
          showDialog({
            title: '接口提示',
            message: `${res.config.url}, ${data.code} @_@: ${data.msg}`,
            theme: 'round-button',
          })
        } else {
          showDialog({
            title: '提示',
            message: `${data.msg}`,
            theme: 'round-button',
          })
        }
        // addErrorLog(res)
      }
      return Promise.reject(data)

      // if (import.meta.env.DEV) {
      //   return Promise.reject(res) // 这样控制台会显示报错日志
      // } else {
      //   return new Promise(() => {}) // 中断promise
      // }
    },
    (error) => {
      closeToast()
      if (error.response) {
        addErrorLog(error.response)
      } else {
        showDialog({ message: '服务器未启动或连接超时' })
      }
      return Promise.reject(error)
    },
  )
  // 错误日志
  /** @param {{ request: { responseURL: string; responseText: string } }} errorInfo */
  function addErrorLog(errorInfo) {
    const {
      request: { responseText, responseURL },
    } = errorInfo
    showDialog({
      title: '接口提示',
      message: `${responseURL}, @_@: ${responseText}`,
      theme: 'round-button',
    })
  }

  return bindApi(service)
}

// const httpRequest = requestFactory()

// 创建常用 open 网关接口请求
export const requestOpen = requestFactory(window.sysConfig.services.wecom)
export const requestWeChat = requestFactory(window.sysConfig.services.weChat)
export const requestAi = requestFactory(window.sysConfig.services.ai)

// 老的方式，接口路径需要手动加网关
export default requestFactory()
