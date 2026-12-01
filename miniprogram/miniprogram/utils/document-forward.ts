type Original = { media_id: string; kind: string; title?: string; mime?: string };
type DocumentItem = { content_id: string; owner_id: string };
type ManagedDocument = DocumentItem & { type: string; read_only?: boolean; media?: Original[] };
type WechatFileAPI = Pick<WechatMiniprogram.Wx, 'openDocument' | 'showModal' | 'showToast'> & {
  shareFileMessage?(options: { filePath: string; fileName?: string; success(): void; fail(error: unknown): void }): void;
};
type ForwardOptions = {
  api: {
    getContent(id: string): Promise<ManagedDocument>;
    downloadWorkbenchMedia(id: string, options: { timeout: number; onProgress(value: number): void }): Promise<string>;
  };
  item: DocumentItem;
  isCurrent(): boolean;
  onStatus?(message: string): void;
  onAccessError?(error: unknown): boolean;
  platform?: WechatFileAPI;
};

async function readOriginal(options: ForwardOptions) {
  const { item } = options;
  const document = await options.api.getContent(item.content_id);
  const asset = item.content_id && item.owner_id && document.content_id === item.content_id &&
    document.owner_id === item.owner_id && document.type === 'document' && !document.read_only &&
    document.media?.find(value => value.kind === 'document');
  if (!asset || !asset.media_id) throw Object.assign(new Error('原文件不存在或无权转发'), { statusCode: 404 });
  return asset;
}

function confirmAction(platform: WechatFileAPI, title: string, content: string, confirmText: string) {
  return new Promise<boolean>(resolve => platform.showModal({
    title, content, confirmText, success: result => resolve(!!result.confirm), fail: () => resolve(false),
  }));
}

function originalFileType(asset: Original) {
  const extension = asset.title?.toLowerCase().split('.').pop();
  if (extension === 'pdf' || extension === 'docx' || extension === 'pptx') return extension;
  if (asset.mime === 'application/pdf') return 'pdf';
  if (asset.mime === 'application/vnd.openxmlformats-officedocument.wordprocessingml.document') return 'docx';
  if (asset.mime === 'application/vnd.openxmlformats-officedocument.presentationml.presentation') return 'pptx';
  return undefined;
}

export async function forwardOriginalDocument(options: ForwardOptions) {
  const { api, isCurrent, onStatus, platform = wx as WechatFileAPI } = options;
  while (isCurrent()) {
    let asset: Original, filePath: string;
    let stage = '读取文档';
    try {
      onStatus?.('正在读取文档…');
      asset = await readOriginal(options);
      if (!isCurrent()) return;
      stage = '下载原文件';
      onStatus?.('正在下载原文件…');
      filePath = await api.downloadWorkbenchMedia(asset.media_id, {
        timeout: 120000,
        onProgress(value) { if (isCurrent()) onStatus?.('正在下载原文件 ' + value + '%'); },
      });
    } catch (error) {
      if (!isCurrent()) return;
      onStatus?.('');
      const status = Number((error as { statusCode?: number })?.statusCode);
      if (options.onAccessError?.(error)) return;
      if ([401, 403, 404].includes(status)) {
        platform.showToast({ title: status === 401 ? '请登录后再转发' : '原文件不存在或无权转发', icon: 'none' });
        return;
      }
      const message = error instanceof Error ? error.message : '请检查网络后重试';
      if (await confirmAction(platform, stage + '失败', message, '重试')) continue;
      return;
    }
    if (!isCurrent()) return;
    onStatus?.('');
    let fallbackMessage = '当前微信需先打开文件，再从右上角菜单转发。';
    if (typeof platform.shareFileMessage === 'function') {
      try {
        await new Promise<void>((resolve, reject) => platform.shareFileMessage!({
          filePath, fileName: asset.title || undefined, success: resolve, fail: reject,
        }));
        return;
      } catch (error) {
        const native = error as { errMsg?: string; errno?: number };
        if (!isCurrent() || String(native?.errMsg || '').toLowerCase().includes('cancel')) return;
        // Native messages can include private file paths. Only log the stage and numeric error code.
        console.warn('微信转发原文件失败', Number(native?.errno) || 0);
        fallbackMessage = '原文件已下载。可打开文件，通过右上角菜单转发给好友。';
      }
    }
    if (!await confirmAction(platform, '通过原文件菜单转发', fallbackMessage, '打开原件') || !isCurrent()) return;
    try {
      // The prompt may stay open while management access changes. Revalidate before opening a cached file.
      const latest = await readOriginal(options);
      if (!isCurrent()) return;
      if (latest.media_id !== asset.media_id) throw new Error('原文件已更新，请重新转发');
      await new Promise<void>((resolve, reject) => platform.openDocument({
        filePath, fileType: originalFileType(asset), showMenu: true, success: () => resolve(), fail: reject,
      }));
    } catch (error) {
      if (isCurrent() && !options.onAccessError?.(error)) {
        platform.showToast({ title: error instanceof Error ? error.message : '原文件无法打开，请重试', icon: 'none' });
      }
    }
    return;
  }
}
