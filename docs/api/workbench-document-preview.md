# 工作台文档逐页预览

用户点击「我的内容」中的文档即可查看第一页，并随阅读进度加载后续页。预览使用已归档的私有 PDF、无宏 DOCX 或无宏 PPTX，新旧草稿均使用已有的原文件。

| 方法与路径（前缀为 `/api/v1/miniprogram/workbench`） | 响应 |
| --- | --- |
| `GET /contents/:id/document-preview` | 成功时按工作台 JSON 格式返回 `data.title` 和 `data.total_pages`。首次访问会生成第一页。 |
| `GET /contents/:id/document-preview/pages/:page` | 成功时直接返回 `image/jpeg` 和 `Cache-Control: private, no-store`。页码从 1 开始。 |
| `GET /contents/:id/document-preview/pages/:page?variant=thumb` | 列表卡片使用最长边 480 像素的 JPEG 封面，按租户、原件和页码复用独立的缩略图缓存。 |

这些接口都要求工作台登录签名，按本次请求的账号及其可管理归属读取文档和附件。每页重新校验权限。上传成功后默认保存为私有草稿。接口返回的页图适合查看图文排版，用户也可以选择「查看原文件」。

相同租户、原件与页码的预览图生成后会写入私有对象存储，重新打开时复用。转换失败可以重试。页码无效返回 400，权限不足或文档不可见返回 403 或 404，内容无法渲染返回 422，转换服务不可用返回 503。配置见[服务端说明](../../service/README.md)。

COS 原件仍保存在既有私有媒体前缀。首次授权预览时，后端把文档暂存到同一桶的 `document-preview` 私有子目录，再由数据万象读取；数据万象无需读取其它私有媒体。暂存和页面缓存过期后会在下一次授权访问时重建。

「我的内容」里的文档菜单可改条目名称、转发原文件或加入合集。改名使用既有 `PATCH /contents/:id` 和当前修订号，保留原文件标识。转发通过微信文件接口发送取得授权的原文件。加入合集使用同归属下的管理端草稿，公开合集只展示已发布作品。

## 微信好友文档卡片

新上传的文档和已有文档都可由有管理权限的作者开启卡片阅读。首次分享沿用工作台的内容预览与发布接口，校验当前修订号、预览令牌和发布幂等键。取得发布令牌前，服务端会确认首页可转换。转换失败时保留草稿，作者可稍后重试。上传、打开预览和转发原文件均保留当前发布状态。

卡片进入 `/pages/contentreader/contentreader?content_id=<id>&content_version=<version>`。接收方沿用图文笔记的阅读权限和访问记录规则。客户可逐页加载，也可点开已加载的页图放大查看。卡片固定到发布时的版本。作者撤回分享后，原卡片及其后续页请求均失效。

| 客户端读取接口（前缀为 `/api/v1/miniprogram/tracking`） | 成功响应 |
| --- | --- |
| `GET /contents/:id/versions/:version` | 已发布文档的阅读信息，类型为 `document`、正文格式为 `document_v1`。 |
| `GET /contents/:id/versions/:version/document-preview` | `data.title` 与 `data.total_pages`。 |
| `GET /contents/:id/versions/:version/document-preview/pages/:page` | 指定页的 JPEG 图像，页码从 1 开始。 |

每次读取都校验发布版本及撤回状态。预览请求过于频繁或服务端转换槽已满时返回 429，可按 `Retry-After` 重试。文件下载仍走工作台授权接口。公开快照将原件标识保存在文档正文中，通用公开媒体列表不包含此文件。已归入合集管理目录的零版本文档条目保持私有，单独分享文档不会更改已有合集的公开清单。
