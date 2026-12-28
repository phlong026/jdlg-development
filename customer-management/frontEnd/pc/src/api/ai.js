// @ts-check
import request from '@/utils/request'

/** @param {ChatParams} data */
export function chatWithMemory(data) {
  return request({
    url: '/iYqueAi/chatWithMemory',
    method: 'post',
    data
  })
}

/** @returns {Promise<import('../utils/http').ApiResponse<string[]>>} */
export function getAvailableModels() {
  return request({
    url: '/iYqueAi/models',
    method: 'get'
  })
}

/** @returns {Promise<import('../utils/http').ApiResponse<import('./aiTypes').FunctionRoute[]>>} */
export function getFunctionRoutes() {
  return request({
    url: '/iYqueAi/functionRoutes',
    method: 'get'
  })
}

/**
 * @typedef {import('../utils/http').Params} ChatParams
 * @typedef {import('../utils/http').Id} ConversationId
 * @typedef {(data: ChatParams, onMessage?: (value: string) => void,
 *   onError?: (error: Error) => void, onComplete?: (value: string) => void | Promise<void>) => Promise<string>} Stream
 */

/** @type {Stream} */
export const chatWithMemoryStream = (data, ...callbacks) =>
  sendStream('/api/iYqueAi/chatWithMemoryStream', data, ...callbacks)

/** @type {Stream} */
export const navigationChatStream = (data, ...callbacks) =>
  sendStream('/api/iYqueAi/navigationChatStream', data, ...callbacks)

/** @param {string} url @param {Parameters<Stream>} args */
async function sendStream(url, ...args) {
  const [data, onMessage, onError, onComplete] = args
  const controller = new AbortController()
  const { signal } = controller
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  let timer
  /** @type {(error: Error) => void} */
  let expire
  /** @type {Promise<never>} */
  const expired = new Promise((_, reject) => { expire = reject })

  function armTimer() {
    clearTimeout(timer)
    timer = setTimeout(() => {
      const error = new Error('响应超时，请稍后重试')
      expire(error)
      controller.abort(error)
    }, 120000)
  }

  async function collect() {
    const headers = Object.assign({
      'Content-Type': 'application/json',
      Authorization: 'Bearer ' + (localStorage.getItem('Admin-Token') || ''),
    }, window.sysConfig.headers)
    const response = await fetch(url, { method: 'POST', headers, body: JSON.stringify(data), signal })
    if (signal.aborted) throw signal.reason || new Error('请求已取消')
    if (!response.ok) throw new Error('HTTP error! status: ' + response.status)
    if (!response.body) throw new Error('响应为空')
    const reader = response.body.getReader()
    const decoder = new TextDecoder()
    let answer = ''
    let buffer = ''
    // Spring 每行加 data:。旧服务也有直接输出正文、最后一帧没有空行的情况。
    /** @param {string} frame */
    function accept(frame) {
      const lines = []
      for (const line of frame.split('\n')) {
        if (line.startsWith(':') || line.startsWith('event:') || line.startsWith('id:') || line.startsWith('retry:')) continue
        if (line.startsWith('data:')) lines.push(line.slice(line[5] === ' ' ? 6 : 5))
        else lines.push(line)
      }
      const content = lines.join('\n')
      if (!content.trim()) return false
      if (content.trim() === '[DONE]') return true
      if (content.includes('"error"')) {
        /** @type {unknown} */
        let payload
        try { payload = JSON.parse(content) } catch (err) {
          // 聊天正文可以是未闭合的 JSON 片段。
          if (!(err instanceof SyntaxError)) throw err
        }
        if (payload && typeof payload === 'object' && 'error' in payload) {
          throw new Error(String(payload.error || '未知错误'))
        }
      }
      armTimer()
      answer += content
      onMessage?.(content)
      return false
    }

    try {
      for (;;) {
        const { done, value } = await reader.read()
        if (signal.aborted) throw signal.reason || new Error('请求已取消')
        buffer += decoder.decode(value, { stream: !done })
        // 跨分片的 CRLF 只能算一次换行。
        const pendingCR = !done && buffer.endsWith('\r')
        const text = pendingCR ? buffer.slice(0, -1) : buffer
        const frames = text.split('\r\n').join('\n').split('\r').join('\n').split('\n\n')
        buffer = (frames.pop() || '') + (pendingCR ? '\r' : '')
        for (const frame of frames) if (accept(frame)) return answer
        if (done) {
          if (buffer.trim()) accept(buffer)
          return answer
        }
      }
    } finally {
      reader.releaseLock()
    }
  }

  armTimer()
  let result
  try {
    result = await Promise.race([collect(), expired])
  } catch (cause) {
    const error = cause instanceof Error ? cause : new Error(String(cause))
    onError?.(error)
    throw error
  } finally {
    clearTimeout(timer)
    controller.abort()
  }
  await onComplete?.(result)
  return result
}

/** @returns {Promise<import('../utils/http').ApiResponse<import('./aiTypes').Conversation[]>>} */
export function getConversationList() {
  return request({
    url: '/ai/conversation/list',
    method: 'get',
    params: { deviceType: 1 }
  })
}

/** @param {ChatParams} data @returns {Promise<import('../utils/http').ApiResponse<import('./aiTypes').Conversation>>} */
export function createConversation(data) {
  return request({
    url: '/ai/conversation/create',
    method: 'post',
    data: { ...data, deviceType: 1 }
  })
}

/** @param {ChatParams} data @returns {Promise<import('../utils/http').ApiResponse<import('./aiTypes').Conversation>>} */
export function updateConversation(data) {
  return request({
    url: '/ai/conversation/update',
    method: 'put',
    data: { ...data, deviceType: 1 }
  })
}

/** @param {ConversationId} conversationId */
export function deleteConversation(conversationId) {
  return request({
    url: `/ai/conversation/delete/${conversationId}`,
    method: 'delete',
    params: { deviceType: 1 }
  })
}

/** @param {ConversationId} conversationId @returns {Promise<import('../utils/http').ApiResponse<import('./aiTypes').ChatMessage[]>>} */
export function getConversationMessages(conversationId) {
  return request({
    url: `/ai/conversation/messages/${conversationId}`,
    method: 'get',
    params: { deviceType: 1 }
  })
}

/** @param {ChatParams} data */
export function saveConversationMessage(data) {
  return request({
    url: '/ai/conversation/message/save',
    method: 'post',
    data: { ...data, deviceType: 1 }
  })
}

/** @param {ConversationId} conversationId @param {ChatParams[]} messages */
export function saveConversationMessages(conversationId, messages) {
  return request({
    url: `/ai/conversation/messages/save/${conversationId}`,
    method: 'post',
    data: { messages, deviceType: 1 }
  })
}

/** @param {ConversationId} conversationId */
export function getConversationDetail(conversationId) {
  return request({
    url: `/ai/conversation/detail/${conversationId}`,
    method: 'get',
    params: { deviceType: 1 }
  })
}
