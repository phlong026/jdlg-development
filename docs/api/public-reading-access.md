# 公开阅读与联系授权接口

本文对应 2026-11-12 本地实现，部署以发布记录为准。

- `GET /api/v1/miniprogram/templates/:id` 只返回已发布的广场模板；收费模板的未解锁响应不提供原图，安全衍生预览缺失时为空。账号详情、下载和写入仍执行各自鉴权及权益校验。
- 已发布内容及合集的固定版本可匿名读取；媒体读取继续验证内容引用、版本、撤回和归属。合集媒体支持 GET、HEAD、Range，私密工作台与定向项目笔记不因此开放。
- `GET /api/v1/miniprogram/tracking/contents/:id/versions/:version/share-cover?format=chat-cover|timeline-cover|chat-soft|timeline-soft` 匿名读取已发布内容固定版本的分享封面。`chat-cover` 与 `timeline-cover` 分别输出 600×480 和 600×600 JPEG，图片等比放大铺满，超出部分居中裁切。`chat-soft` 与 `timeline-soft` 使用相同尺寸完整等比显示原图，空余位置用原图色彩柔化铺底。旧参数 `chat`、`timeline`、`chat-full` 和 `timeline-full` 继续有效，返回相同全图版本。发布后尝试预生成两种居中裁切封面。各衍生图按版本及格式缓存，每次读取均核对公开状态和撤回记录。封面优先使用作品指定图片，缺失或无法解码时尝试正文首图。未配置封面图且仅含单个私有 COS MP4 的已发布版本，可以在启用 `CONTENT_VIDEO_COVER_FRAMES_ENABLED=true` 时生成视频封面。各格式复用同一帧。无封面来源返回 404，无法解码可返回 422。存储或暂时取帧失败返回 503，繁忙时返回 429。
- `POST /api/v1/miniprogram/public-share-links` 仅为已发布的公开内容或合集固定版本生成普通微信 URL Link，限制访问频率。该链接不携带跟踪分享凭证，带普通分享标记以避免接收页面建立访问分析会话。撤回后读取及新链接生成均受原权限校验。
- `GET /api/v1/miniprogram/customer-service/contact-consent` 查询业务联系同意状态；`PUT` 须携带当前用途和版本以及用户选择。该选择独立于登录、手机号验证和访问分析。
- 账号绑定手机号须当前用途及版本的有效同意才可用于业务联系；用户撤回后本地线索读取隐藏该来源号码。账号绑定手机号暂不外送 CRM；历史远端副本清理需另行执行。
