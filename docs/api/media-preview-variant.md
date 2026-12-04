# 图文阅读展示图

下列已有媒体读取接口支持可选查询参数 `variant=preview`：

- `GET /api/v1/miniprogram/workbench/media/:id`
- `GET /api/v1/miniprogram/tracking/media/:id`
- `GET /api/v1/shared-image/:ticket`（已签发的图片凭证）
- `GET /api/v1/miniprogram/tracking/project-collections/:id/versions/:version/items/:position/media/:media_id`

服务先执行各接口原有的登录、素材归属、发布版本、合集位置及撤回状态校验，再生成展示图；查询参数不会扩大访问权限。JPEG、PNG、WebP 大图按比例缩放到最长边最多 1280 像素。只有生成结果小于原文件时才返回派生图，否则回退原文件。小图、GIF、其他文件、带 `Range` 的请求及 `HEAD` 请求继续返回原有内容。

不传 `variant` 时行为保持不变，可继续用于“查看原图”。展示图响应沿用私有、不可缓存策略。客户端可先请求 `variant=preview`，解码失败时回退同一路径去掉该参数；后续图片可在进入可视区时再请求。
