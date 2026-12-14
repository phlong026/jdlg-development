# 公开阅读与联系授权接口

最近更新于 2026-12-14。部署版本见发布记录。

- `GET /api/v1/miniprogram/templates/:id` 只返回已发布的广场模板；收费模板的未解锁响应不提供原图，安全衍生预览缺失时为空。账号详情、下载和写入仍执行各自鉴权及权益校验。
- 工作台发布的笔记适用 `requires_login`。图文、视频、文档、模板转成的独立笔记和旧卡片的固定版本均在核验当前小程序账号、头像和昵称后返回正文。需要登录返回 401，资料待补齐返回 428。阅读接口通过 `X-Content-Requires-Login: 1` 标识这两种情况。首页、原始公开模板详情、公开合集目录和分享封面可由游客查看。打开合集中的作品时，按该作品自己的来源执行登录要求。
- 媒体和文档预览执行相同的阅读权限，并验证内容引用、固定版本、撤回和归属。合集媒体支持 GET、HEAD、Range。定向的项目笔记和待确认方案使用专属分享凭证及其原有访问权限。
- 客户端按当前有效会话读取已保存的头像、昵称。首次缺少资料时在登录页补齐，后续打开另一份笔记或方案直接读取该账号资料。每份内容仍核验自己的分享权限与版本，正文成功显示后才自动登记本次查看。
- `GET /api/v1/miniprogram/tracking/contents/:id/versions/:version/share-preview` 允许游客读取已公开发布的工作台笔记卡片。响应 `data` 含 `content_id`、`version` 和 `title`。公开主页可见的作者可有 `author.display_name` 和有效的已保存头像 `author.avatar`。请求可通过 `X-Share-Token` 传入原卡片凭证。仅当该凭证有效、指向当前笔记同一版本且分享账号为公开作者本人时才返回 `shared_by_author: true`。其余情况只展示作品署名，不公开其他转发人的信息。可选的 `summary` 仅取该版本好友转发文案 `share_copy` 的前 40 个字符，不从正文摘录。无预览时使用通用提示。接口按固定版本检查公开状态，禁用响应缓存，不登记阅读。版本号必须为正整数。未发布、已撤回、关联项目、只读或非工作台内容返回 404。此接口不提供正文、原图、联系人信息或阅读凭证。
- `GET /api/v1/miniprogram/tracking/contents/:id/versions/:version/share-cover?format=chat-cover|timeline-cover|chat-soft|timeline-soft` 匿名读取已发布内容固定版本的分享封面。`chat-cover` 与 `timeline-cover` 分别输出 600×480 和 600×600 JPEG，图片等比放大铺满，超出部分居中裁切。`chat-soft` 与 `timeline-soft` 使用相同尺寸完整等比显示原图，空余位置用原图色彩柔化铺底。旧参数 `chat`、`timeline`、`chat-full` 和 `timeline-full` 继续有效，返回相同全图版本。发布后在有界后台任务中预生成 480 列表图及两种居中裁切分享封面。各衍生图按版本及格式缓存，每次读取均核对公开状态和撤回记录。封面优先使用作品指定图片，缺失或无法解码时尝试正文首图。未配置封面图且仅含单个私有 COS MP4 的已发布版本，可以在启用 `CONTENT_VIDEO_COVER_FRAMES_ENABLED=true` 时生成视频封面；列表图与各分享格式按媒体 ID 复用同一个持久化帧。加 `defer=1` 时只读缓存：未就绪返回空响应 `202` 及 `Retry-After: 1`，并尝试加入有界、去重的后台任务；就绪后返回 JPEG。无封面来源返回 404，无法解码可返回 422。未使用 `defer=1` 的旧客户端保持原有同步行为，存储或暂时取帧失败返回 503，繁忙时返回 429。
- 新分享先通过 `POST /api/v1/miniprogram/tracking/shares` 取得分享凭证。复制网页链接时，登录账号使用 `POST /api/v1/miniprogram/tracking/share-entries` 提交自己的 `share_token`，取得 `web_url`。旧的 `POST /api/v1/miniprogram/public-share-links` 返回 HTTP 410，提示更新小程序。此前签发的微信 URL Link 在有效期内继续打开原阅读页，按目标固定版本的公开和撤回状态校验。
- `GET /api/v1/miniprogram/customer-service/contact-consent` 查询业务联系同意状态；`PUT` 须携带当前用途和版本以及用户选择。该选择独立于登录、手机号验证和访问分析。
- 账号绑定手机号须当前用途及版本的有效同意才可用于业务联系；用户撤回后本地线索读取隐藏该来源号码。账号绑定手机号暂不外送 CRM；历史远端副本清理需另行执行。
