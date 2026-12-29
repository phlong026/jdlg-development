import request from '@/utils/request'

export const synchShortLink = () => request.post('/iyQue/shortLink/synchShortLink')
export * from '../conversationLinks'
