import { getWxTicket, getAgentTicket } from '@/api/common'
import store from '@/stores'
import { closeToast, showLoadingToast } from 'vant'
import { getWxCode } from '@/utils/index'

/** @param {import('vue-router').Router} router */
export default function permission(router) {
  router.beforeEach(async (to, from, next) => {
    closeToast()
    /* 路由发生变化修改页面title */
    if (typeof to.meta.title === 'string' && to.meta.title) {
      document.title = to.meta.title
    }
    // 通过config接口注入权限验证配置
    // 所有需要使用JS-SDK的页面必须先注入配置信息，否则将无法调用（同一个url仅需调用一次，对于变化url的SPA（single-page application）的web app可在每次url变化时进行调用）
    try {
      if (!to.meta?.noAuth) {
        showLoadingToast({})
        await (to.meta?.authType === 'wechat' ? getWxCode() : store().login())
        if (import.meta.env.PROD && to.meta?.wxSDKConfigType !== 'no') {
          await wxConfig(to.meta?.authType === 'wechat' ? 'wechat' : 'wecom')
        }
        closeToast()
      }
      next()
    } catch {
      closeToast()
      next(false)
    }
  })

  // router.afterEach(() => {
  //   document.getElementById('loader-wrapper').className = 'loaded'
  // })
}

/**
 * @param {'wechat' | 'wecom'} type
 * @returns {Promise<void>}
 */
function wxConfig(type) {
  try {
    return new Promise((resolve, reject) => {
      if (type === 'wechat') {
        getWxTicket(window.location.href.split('#')[0]).then(({ data }) => {
          let { timestamp, nonceStr, signature } = data
          if (!window.wx) return reject(new Error('微信 SDK 未加载'))
          window.wx.config({
            beta: true,
            debug: true,
            appId: sessionStorage.getItem('weAppId'),
            timestamp, // 必填，生成签名的时间戳
            nonceStr, // 必填，生成签名的随机串
            signature, // 必填，签名，见附录-JS-SDK使用权限签名算法
            jsApiList: ['getLocation', 'chooseImage', 'previewImage'], //必填
            openTagList: ['wx-open-launch-weapp'],
            success: () => {
              resolve(undefined)
            },
            fail: (res) => {
              alert('config失败:' + JSON.stringify(res))
              if (res.errMsg.indexOf('function not exist') > -1) {
                alert('版本过低请升级')
              }
              reject()
            },
          })
        }).catch(reject)
      } else {
        getAgentTicket(window.location.href.split('#')[0]).then(({ data }) => {
          let { timestamp, nonceStr, signature } = data
          setTimeout(() => {
            if (!window.ww?.register) return reject(new Error('企微 SDK 未加载'))
            window.ww.register({
              // beta: true, // 必须这么写，否则wx.invoke调用形式的jsapi会有问题
              // debug: true,
              corpId: sessionStorage.corpId, // 必填，企业微信的corpid，必须与当前登录的企业一致
              agentId: sessionStorage.agentId, // 必填，企业微信的应用id （e.g. 1000247）
              // timestamp, // 必填，生成签名的时间戳
              // nonceStr, // 必填，生成签名的随机串
              // signature, // 必填，签名，见附录-JS-SDK使用权限签名算法
              jsApiList: [
                'sendChatMessage',
                'getContext',
                'getCurExternalContact',
                'getCurExternalChat',
                'openEnterpriseChat',
                'shareToExternalContact',
                'shareToExternalChat',
                'navigateToAddCustomer',
                'openEnterpriseChat',
                'openExistedChatWithMsg',
                'shareToExternalMoments',
              ], //必填
              getAgentConfigSignature: () => {
                // 根据 url 生成应用签名，生成方法同上，但需要使用应用的 jsapi_ticket
                return { timestamp, nonceStr, signature }
              },
              onAgentConfigSuccess: () => {
                // 回调
                // alert('agentId成功:')
                resolve(undefined)
              },
              onAgentConfigFail: (res) => {
                alert('agent config失败:' + JSON.stringify(res))
                if (res.errMsg.indexOf('function not exist') > -1) {
                  alert('版本过低请升级')
                }
                reject()
              },
              onAgentConfigComplete: () => {},
            })
          }, 20)
        }).catch(reject)
      }
    })
  } catch (error) {
    if (error) alert(JSON.stringify(error))
    return Promise.reject()
  }
}
