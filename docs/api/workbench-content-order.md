# 工作台内容列表排序

`GET /api/v1/miniprogram/workbench/contents`

“我的内容”在筛选、排序和分页前排除模板广场详情页、AI 工具详情页和操作页的只读访问快照。已有快照仍用于客户跟踪。用户主动另存的模板笔记和 AI 生成结果会显示为草稿，发布后仍保留同一张卡片。同名作品按各自的内容 ID 独立展示。

| sort | 排列规则 |
| --- | --- |
| 省略或 `created_at` | 按创建时间从新到旧。早期作品缺少创建时间时用存量记录的兼容时间。 |
| `page_views` | 按现有浏览统计留存期内的有效浏览次数从高到低，跨内容版本累计。同一访客多次有效浏览分别计数，同次数按创建时间从新到旧。 |
| `collection` | 按本人可管理的合集分组，分组按合集名称排列。同一作品属于多个合集时归入最近创建的合集。组内按创建时间从新到旧，未归入合集的内容最后显示。 |

按查看数排序时，`items[].page_views` 是匹配内容及授权归属的汇总值。该接口继续使用工作台管理权限。访客、分享及访问明细仍由各自接口校验查看权限。按合集分组时，有所属合集的作品返回 `items[].collection_id` 和 `items[].collection_title`。

关键字、内容类型和归属筛选先于排序和分页。下一页沿用原筛选、`sort`、`as_of` 和 `metric_version`，使用 `next_cursor`。修改排序或筛选时重新取第一页。合集成员或名称改变导致游标失效时返回 409，可刷新列表。

## 列表封面

`GET /api/v1/miniprogram/workbench/media/:id/cover` 接受和工作台原图相同的登录签名与素材归属校验。成功时直接返回私有 JPEG，等比居中裁切为方形，边长最多 480 像素，小图保持原有清晰度。非图片、素材不存在或账号无权读取时返回 404，存储或生成失败时返回 503。响应使用 `Cache-Control: private, no-store`。

客户端优先选择现有封面，其次选择图集正文中首张有效图片或已有图片素材。下载并发受限，列表只请求缩略图。文档在列表中显示文件占位，点开进入分页预览。使用生产 COS 配置时，派生图存放于原私有前缀下独立的 `workbench-covers` 目录，复用源素材身份校验和服务端缓存。原文件继续用于已有阅读、预览和播放路径。

## 工作台图片上传

`POST /api/v1/miniprogram/workbench/media` 接收带 `kind=image`、`owner_id`、`rights` 和 `file` 的 multipart 请求，沿用工作台签名及归属校验。服务按文件内容确认格式，单张原图最多 10 MiB。JPEG、PNG、GIF、WebP 保留上传字节。配置开放转换后，可解码的 HEIC/HEIF 转为单张 JPG，响应额外返回 `converted_from_heif: true`，后续全屏和下载均使用转换的 JPG。原始 HEIC/HEIF 无服务端副本。

`GET /api/v1/miniprogram/workbench/context` 的 `image_heif_conversion` 表示上传入口已开启 HEIC/HEIF 转换。原图或转换结果超限返回 413。格式或解码不合格返回 400，转换未开启、繁忙或工具不可用返回 503。
