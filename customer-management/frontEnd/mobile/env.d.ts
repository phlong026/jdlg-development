/// <reference types="vite/client" />

interface Window {
  sysConfig: {
    TOKEN: string
    _packDateTime: string
    _mode: string
    BASE_API?: string
    BASE_URL: string
    PRIVIEW_URL?: string
    RUN_ENV: string
    SYSTEM_NAME: string
    services: { wecom: string; weChat: string; ai: string }
  }
  MP4Box?: {
    createFile(): {
      appendBuffer(data: ArrayBuffer & { fileStart: number }): void
      onReady: (info: unknown) => void
      onError: (error: unknown) => void
    }
  }
  VConsole?: typeof import('vconsole').default
  wx?: {
    config(options: WeChatSignature & {
      beta: boolean
      debug: boolean
      appId: string | null
      jsApiList: string[]
      openTagList: string[]
      success(): void
      fail(result: { errMsg: string }): void
    }): void
  }
  ww?: {
    register?: (options: {
      corpId: string
      agentId: string
      jsApiList: string[]
      getAgentConfigSignature(url: string): WeChatSignature
      onAgentConfigSuccess(): void
      onAgentConfigFail(result: { errMsg: string }): void
      onAgentConfigComplete(): void
    }) => void
    navigateToAddCustomer?: () => void
    getContext?: () => Promise<{ errMsg: string; entry: string }>
    sendChatMessage?: (message: { msgtype: string }) => Promise<{ errMsg: string }>
  }
}

interface WeChatSignature {
  timestamp: number
  nonceStr: string
  signature: string
}
declare const __PACK_DATETIME__: string

// qs 未附带声明。只描述此项目实际使用的数组序列化入口。
declare module 'qs' {
  export function stringify(params: Record<string, unknown>, options: { arrayFormat: 'brackets' }): string
}
