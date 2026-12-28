// IYqueAiConversation 与 IYqueAiConversationMessage 的页面读取字段。
export type ModelSettings = {
  modelName: string
  role: string
  temperature: number
  topP: number
  maxHistoryRounds: number
}

export type Conversation = Partial<ModelSettings> & {
  conversationId: string
  title: string
  mode: string
  lastMessage?: string | null
  lastMessageTime?: string | null
}

export type ChatMessage = { type: string; content: string; timestamp: string }
export type FunctionRoute = { path: string; title: string; category: string; description: string }
