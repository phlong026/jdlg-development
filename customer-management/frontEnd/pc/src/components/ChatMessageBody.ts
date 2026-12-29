import { h, type VNode } from 'vue'

type Navigate = (path: string) => void
type Recommendation = { path: string; title: string; reason?: string }

// The server recommends paths such as /manage/customer. Only route paths go to
// Vue Router. Never turn message text into markup, event attributes or script.
function routePath(value: string) {
  const path = value.startsWith('#/') ? value.slice(1) : value
  if (!path.startsWith('/') || path.startsWith('//') || /[\s\\<>"'`\u0000-\u001f]/.test(path)) return
  return path
}

function webLink(value: string) {
  if (!/^https?:\/\//i.test(value) || /[\s\\<>"'`\u0000-\u001f]/.test(value)) return
  try {
    return new URL(value).href
  } catch {
    return
  }
}

function routeEvents(path: string, navigate: Navigate) {
  return {
    role: 'link', tabindex: 0,
    onClick: () => navigate(path),
    onKeydown: (event: KeyboardEvent) => {
      if (event.key === 'Enter') navigate(path)
    },
  }
}

function inline(text: string, navigate: Navigate, depth = 0): (string | VNode)[] {
  if (depth >= 4) return [text]
  const result: (string | VNode)[] = []
  const tokens = /`([^`]+)`|\[([^\]]+)\]\(([^)]+)\)|(\*{1,3})([^*]+)\4/g
  let start = 0
  for (const match of text.matchAll(tokens)) {
    const [token, code, label, url, stars, body] = match
    result.push(text.slice(start, match.index))
    start = match.index! + token.length
    if (code) {
      result.push(h('code', { class: 'inline-code' }, code))
    } else if (url) {
      const path = routePath(url)
      const href = webLink(url)
      if (path) result.push(h('a', { class: 'md-route-link', 'data-path': path, ...routeEvents(path, navigate) }, label))
      else if (href) result.push(h('a', { class: 'md-link', href, target: '_blank', rel: 'noopener noreferrer' }, label))
      else result.push(token)
    } else {
      const children = inline(body, navigate, depth + 1)
      if (stars.length === 3) result.push(h('strong', [h('em', children)]))
      else if (stars.length === 2) result.push(h('strong', { class: 'md-bold' }, children))
      else result.push(h('em', { class: 'md-italic' }, children))
    }
  }
  result.push(text.slice(start))
  return result
}

function cards(items: Recommendation[], navigate: Navigate, showPath: boolean) {
  return h('div', { class: 'route-recommendations' }, [
    h('div', { class: 'route-recommendations-title' }, '推荐功能：'),
    h('div', { class: 'route-recommendations-list' }, items.map((item, index) => {
      const path = routePath(item.path)
      return h('div', { class: 'route-item', ...(path && routeEvents(path, navigate)) }, [
        h('div', { class: 'route-item-header' }, [
          h('span', { class: 'route-item-index' }, String(index + 1)),
          h('span', { class: 'route-item-title' }, item.title),
        ]),
        item.reason && h('div', { class: 'route-item-reason' }, item.reason),
        h('div', { class: 'route-item-path' }, path ? '点击跳转' + (showPath ? ' → ' + item.path : '') : item.path),
      ])
    })),
  ])
}

function jsonCards(code: string) {
  try {
    const value: unknown = JSON.parse(code)
    if (!value || typeof value !== 'object' || !('recommendations' in value)) return
    const items = value.recommendations
    if (Array.isArray(items) && items.length && items.every(item => item &&
      typeof item.path === 'string' && typeof item.title === 'string' &&
      (item.reason == null || typeof item.reason === 'string'))) {
      return items as Recommendation[]
    }
  } catch {
    // Incomplete streamed JSON stays visible as code until it can be parsed.
  }
}

function paragraphs(text: string, navigate: Navigate) {
  const result: VNode[] = []
  const routes: Recommendation[] = []
  let list: VNode[] = []
  let ordered = false
  const flush = () => {
    if (!list.length) return
    result.push(h(ordered ? 'ol' : 'ul', { class: ordered ? 'md-ordered-list' : 'md-list' }, list))
    list = []
  }
  for (const line of text.split(/\r?\n/)) {
    const route = /^\s*\d+\.\s*\[([^\]]+)\]\(([^)]+)\)\s*[-－—]\s*(.*)$/.exec(line)
    if (route && routePath(route[2])) {
      flush()
      routes.push({ title: route[1], path: route[2], reason: route[3].trim() })
      continue
    }
    const item = /^\s*(\d+\.|[-*+])\s+(.+)$/.exec(line)
    if (item) {
      const numbered = item[1].endsWith('.')
      if (ordered !== numbered) flush()
      ordered = numbered
      list.push(h('li', { class: ordered ? 'md-ordered-item' : 'md-list-item' }, inline(item[2], navigate)))
      continue
    }
    flush()
    if (!line.trim()) continue
    const heading = /^(#{1,3}) (.+)$/.exec(line)
    if (heading) {
      const tag = 'h' + heading[1].length
      result.push(h(tag, { class: 'md-' + tag }, inline(heading[2], navigate)))
    } else if (line === '---') {
      result.push(h('hr', { class: 'md-hr' }))
    } else if (line.startsWith('> ')) {
      result.push(h('div', { class: 'md-blockquote' }, [h('blockquote', { class: 'md-quote' }, inline(line.slice(2), navigate))]))
    } else {
      result.push(h('p', { class: 'md-paragraph' }, inline(line, navigate)))
    }
  }
  flush()
  if (routes.length) result.unshift(cards(routes, navigate, false))
  return result
}

export default function ChatMessageBody({ content, navigate }: { content: string; navigate: Navigate }) {
  const nodes: VNode[] = []
  const text = (content || '').replace(/^data:\s?/gm, '')
  let start = 0
  for (const block of text.matchAll(/```(\w*)\r?\n?([\s\S]*?)```/g)) {
    nodes.push(...paragraphs(text.slice(start, block.index), navigate))
    start = block.index! + block[0].length
    const code = block[2].trim()
    const items = block[1] === 'json' && jsonCards(code)
    nodes.push(items ? cards(items, navigate, true) :
      h('pre', { class: 'code-block' }, [h('code', { class: 'language-' + (block[1] || 'text') }, code)]))
  }
  nodes.push(...paragraphs(text.slice(start), navigate))
  return nodes
}
