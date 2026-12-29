<template>
  <div class="content-box">
    <van-button style="margin: 15px" type="primary" v-if="$route.query.isBack" @click="$router.back()">返回</van-button>
    <!-- 图文 -->
    <div v-if="contentObj.mediaType == '9'">
      <div class="title">{{ contentObj.materialName }}</div>
      <!-- <div class="pic">{{ contentObj.coverUrl }}</div> -->
      <van-image class="pic" :src="contentObj.coverUrl" v-if="contentObj.coverUrl" />
      <div class="content">{{ contentObj.content }}</div>
    </div>
    <!-- 文件，外链 -->
    <iframe :src="fileUrl" class="iframeClass" v-else-if="['3', 'file', '19'].includes(contentObj.mediaType)"></iframe>
    <!-- 文章 -->
    <div v-else-if="contentObj.mediaType == '12'">
      <div class="title">{{ contentObj.materialName }}</div>
      <p v-html="contentObj.content"></p>
    </div>
    <!-- 视频 -->
    <div v-else-if="['2', 'video'].includes(contentObj.mediaType)">
      <video class="video" controls webkit-playsinline="true" playsinline="true" :autoplay="false" preload="auto">
        <!-- <video
        class="video"
        controls
        webkit-playsinline="true"
        playsinline="true"
        :autoplay="false"
        preload="auto"
        :poster="contentObj.coverUrl"
      > -->
        <source :src="contentObj.materialUrl" type="video/mp4" />
      </video>
    </div>
    <!-- 海报 -->
    <div v-else-if="contentObj.mediaType == '5'">
      <van-image class="pic" :src="contentObj.materialUrl" v-if="contentObj.materialUrl" />
    </div>

    <!-- <van-popup v-model="show" round :close-on-click-overlay="false" class="show-pop">
      <h2>提示</h2>
      <p class="show-content">
        <span>
          我们代表企业用户申请获取您的查阅素材的查看次数、时长等信息。您可通过访问
          <a target="_blank" :href="privacyPolicy" class="light">《隐私政策》</a>
          查阅完整隐私政策内容。
        </span>
      </p>

      <p class="show-content">
        <span>
          您点击”同意“即表示您已阅读并同意我们
          <a target="_blank" :href="privacyPolicy" class="light">《隐私政策》</a>
          处理您的个人信息，我们承诺将全力保护您的个人信息；如您点击不同意，将可能导致后续无法继续使用我们的产品和服务。
        </span>
      </p>
      <div class="footer">
        <span @click="show = false">不同意</span>
        <span @click="agree">同意</span>
      </div>
    </van-popup> -->
  </div>
</template>
<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { useRoute } from 'vue-router'
import { closeToast, showToast } from 'vant'
import { getWxCode } from '@/utils/index'
import { findMaterial, verifyReader, type MaterialDetail } from './api'

defineOptions({ name: 'ChatMaterialDetail' })

const route = useRoute()
function param(name: string) {
  const value = route.query[name]
  return typeof value === 'string' ? value : ''
}
const materiaId = param('materiaId')
const otherModle = param('otherModle')
const url = param('materialUrl')
const type = param('mediaType')
const contentObj = ref<MaterialDetail>({ mediaType: '', materialUrl: '' })
const fileUrl = ref('')
const query = {
  contentId: '', openid: '', unionid: '', nickName: '', avatar: '',
  sendUserId: param('userId'), talkId: param('talkId'), viewWatchTime: null, resourceType: '',
}

function base64Encode(value: string) {
  const bytes = new TextEncoder().encode(value)
  return btoa(Array.from(bytes, byte => String.fromCharCode(byte)).join(''))
}

function previewFile(source: string) {
  const viewport = document.querySelector<HTMLMetaElement>('meta[name=viewport]')
  if (viewport) viewport.content = ''
  const prefix = window.sysConfig.PRIVIEW_URL
  fileUrl.value = prefix ? prefix + encodeURIComponent(base64Encode(source)) : source
}

async function getMaterialId(id: string) {
  const data = await findMaterial(id)
  contentObj.value = data
  if (data.materialName) document.title = data.materialName
  query.resourceType = data.resourceType ?? ''
  query.contentId = data.id ?? ''
  if (data.mediaType === '3') previewFile(data.materialUrl)
  else if (data.mediaType === '19') fileUrl.value = data.materialUrl
}

let ws: WebSocket | undefined
let heartbeat: number | undefined
let disposed = false
const closeEvent = document.visibilityState ? 'visibilitychange' : 'pagehide'

function close() {
  if (heartbeat !== undefined) window.clearInterval(heartbeat)
  heartbeat = undefined
  ws?.close()
  ws = undefined
}

function onVisibilityChange() {
  if (!document.visibilityState || document.visibilityState === 'hidden') close()
}

function addView() {
  if (disposed) return
  const api = window.sysConfig.BASE_API
  if (!api) throw new Error('缺少素材访问服务配置')
  const socket = new WebSocket('wss://' + new URL(api).host + '/ws/wx-api/material/websocket/action/addView', [
    sessionStorage.token,
  ])
  ws = socket
  document.addEventListener(closeEvent, onVisibilityChange)
  socket.onopen = () => socket.send(JSON.stringify({ type: 1, ...query }))
  heartbeat = window.setInterval(() => {
    if (socket.readyState === WebSocket.OPEN) socket.send(JSON.stringify({ type: 0 }))
  }, 15000)
  socket.onclose = () => {
    if (ws === socket) close()
  }
}

onBeforeUnmount(() => {
  disposed = true
  document.removeEventListener(closeEvent, onVisibilityChange)
  close()
})

async function loadDetail() {
  if (url && type) {
    contentObj.value = { mediaType: type, materialUrl: url }
    if (type === 'file') previewFile(url)
    return
  }
  if (!otherModle && navigator.userAgent.toLowerCase().includes('micromessenger') && !navigator.userAgent.includes('wxwork')) {
    const user = await getWxCode()
    if (!user || typeof user !== 'object' || !user.openId) {
      closeToast()
      return
    }
    query.openid = user.openId
    query.unionid = user.unionId
    query.nickName = user.nickName
    query.avatar = user.avatar
    await verifyReader(user.openId)
    await getMaterialId(materiaId)
    addView()
  } else {
    await getMaterialId(materiaId)
  }
}

loadDetail().catch(error => {
  showToast(error instanceof Error ? error.message : '授权或素材加载异常，请刷新重试')
})
defineExpose({ getMaterialId, base64Encode, addView, close })
</script>

<style lang="scss" scoped>
// .show-pop {
//   padding: 10px;
//   h2 {
//     margin-bottom: 20px;
//   }
//   p {
//     margin-bottom: 20px;
//   }
// }
// .show-content {
//   width: 220px;
//   font-size: 14px;
//   span {
//     line-height: 20px;
//   }
// }
// .light {
//   color: #2c8cf0;
// }
// .footer {
//   margin-top: 20px;
//   display: flex;
//   justify-content: flex-end;
//   span {
//     cursor: pointer;
//     font-size: 14px;
//   }
//   span:nth-child(1) {
//     color: #aaa;
//     margin-right: 20px;
//   }
//   span:nth-child(2) {
//     color: #2c8cf0;
//   }
// }
// .content-box {
//   padding: 10px;
//   padding-top: 20px;
// }
.title {
  width: 100%;
  text-align: center;
  color: #000;
  margin-bottom: 20px;
}
.pic {
  width: 100%;
  margin: 20px 0;
}
.content {
  color: #333;
  font-size: 12px;
  line-height: 16px;
}
.iframeClass {
  width: 100%;
  height: 100%;
  border: 0;
}
</style>
