'use strict';

// DownloadTask reports response headers separately on some WeChat clients.
// A missing header is supported during a rolling upgrade and falls back to
// the existing metadata endpoint, without downloading the same image again.
type DownloadFirstPage = (receive: (headers: Record<string, string>) => void) => Promise<string>;

async function readFirstPage(download: DownloadFirstPage, id: string, version?: number) {
  let metadata: Record<string, unknown> | undefined;
  let mismatch = false;
  const localPath = await download(headers => {
    const key = Object.keys(headers || {}).find(name => name.toLowerCase() === 'x-document-preview');
    if (!key) return;
    try {
      const data: Record<string, unknown> = JSON.parse(decodeURIComponent(headers[key]));
      if (!data || typeof data !== 'object' || Array.isArray(data)) return;
      if ((data.content_id != null && data.content_id !== id) ||
          (version != null && data.version != null && data.version !== version)) {
        mismatch = true;
        return;
      }
      if (data.content_id === id && typeof data.total_pages === 'number' && Number.isSafeInteger(data.total_pages) && data.total_pages > 0 &&
          (version == null ? typeof data.read_only === 'boolean' && Number.isInteger(data.revision) : data.version === version)) {
        metadata = data;
      }
    } catch (error) {
      console.warn('文档首页信息不可用，将重新核对页数');
    }
  });
  if (mismatch) throw Object.assign(new Error('文档版本不一致，请重新打开'), { statusCode: 404 });
  return { localPath, metadata };
}
module.exports = { readFirstPage };
export {};
