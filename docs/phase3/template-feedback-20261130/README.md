# 模板详情与评论治理

## 行为

- 模板详情取消“仅展示”状态徽标，近30天浏览放在正文描述后。
- 底部固定区第一行是点赞、收藏、分享、下载；第二行是“另存为图文笔记”和“做同款”。
- 有个人内容创作权限的账号可通过 `POST /api/v1/miniprogram/workbench/contents/from-template` 另存已发布的模板广场作品，副本和媒体归当前账号的个人草稿。其他作者及平台作品标记为授权素材，并保留模板来源。付费模板在解锁前仅能转存已公开的预览图，解锁后可另存原图。
- 服务器从模板记录读取图片地址。下载本站旧 COS 域名下不带查询参数的图片时使用 `static.jiadilingguang.com`，原始地址仍用于素材去重。带查询参数的地址保留原主机。
- 管理端做同款提示词在无运营覆盖时直接显示实际默认词；保存时仍只写运营覆盖字段。
- 管理端模板编辑中可查看并删除评论。删除 SQL 同时限定 `template_id` 与 `comment_id`，避免跨模板误删。

## 接口

- `GET /api/v1/management/templates/:id/comments?page=1&page_size=100`
- `DELETE /api/v1/management/templates/:id/comments/:comment_id`

## 回归检查

- `CGO_ENABLED=0 go test ./route ./model`
- `node --test tests/template-detail-moments-share.test.js`
- `node --test scripts/template-editor.test.mjs`
- `npm run typecheck` （小程序与管理端）
- `npm run build` （管理端）
