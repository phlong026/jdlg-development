type DocumentContent = {
  content_id: string;
  owner_id?: string;
  type: string;
  body_format?: string;
  revision: number;
  version: number;
  status: string;
  read_only?: boolean;
};

type DocumentShareAPI = {
  getContent(id: string): Promise<DocumentContent>;
  previewContent(id: string, revision: number, timeout?: number): Promise<{ preview_token?: string }>;
  publishContent(id: string, revision: number, preview: string, key: string): Promise<{ content: DocumentContent }>;
  mutationKey(prefix: string): string;
};

function validateDocument(content: DocumentContent, expected: DocumentContent) {
  if (!content || content.content_id !== expected.content_id || content.owner_id !== expected.owner_id
    || content.type !== 'document' || content.body_format !== 'document_v1' || content.read_only) {
    throw new Error('文档已更新或不可分享，请刷新后重试');
  }
}

export async function ensureDocumentPublished(api: DocumentShareAPI, expected: DocumentContent, current: () => boolean) {
  if (!expected || expected.read_only || !current()) return undefined;
  const content = await api.getContent(expected.content_id);
  if (!current()) return undefined;
  validateDocument(content, expected);
  if (content.status === 'published' && Number(content.version) > 0) return content;
  if (Number(content.revision) !== Number(expected.revision) || content.status !== expected.status
    || Number(content.version) !== Number(expected.version)) throw new Error('文档已更新，请刷新后重试');
  if (content.status === 'revoked') throw new Error('文档已撤回，如需重新分享请重新上传');
  if (content.status !== 'draft') throw new Error('当前文档无法分享，请刷新后重试');
  const preview = await api.previewContent(content.content_id, Number(content.revision), 60000);
  if (!current()) return undefined;
  const previewToken = String(preview?.preview_token || '');
  if (!previewToken) throw new Error('文档发布校验未完成，请重试');
  const result = await api.publishContent(content.content_id, Number(content.revision), previewToken, api.mutationKey('document-customer-share'));
  if (!current()) return undefined;
  validateDocument(result?.content, expected);
  if (result.content.status !== 'published' || Number(result.content.version) < 1) throw new Error('文档未完成发布，请重试');
  return result.content;
}

export function documentReaderURL(content: Pick<DocumentContent, 'content_id' | 'version'>) {
  return '/pages/contentreader/contentreader?content_id=' + encodeURIComponent(content.content_id)
    + '&content_version=' + encodeURIComponent(String(content.version));
}

export function confirmDocumentCustomerShare(client: typeof wx) {
  return new Promise<boolean>(resolve => client.showModal({
    title: '分享给客户', content: '发布后，客户可通过小程序卡片分页阅读这份文档。需要停止访问时可随时撤回。',
    confirmText: '发布分享', success: result => resolve(!!result.confirm), fail: () => resolve(false),
  }));
}

export function requestDocumentRevokeReason(client: typeof wx) {
  return new Promise<string>(resolve => client.showModal({
    title: '撤回客户访问', content: '撤回后，已经发出的文档卡片将无法继续阅读。', editable: true,
    placeholderText: '填写撤回原因', confirmText: '确认撤回', confirmColor: '#a12622',
    success: result => resolve(result.confirm ? String(result.content || '').trim() : ''), fail: () => resolve(''),
  }));
}
