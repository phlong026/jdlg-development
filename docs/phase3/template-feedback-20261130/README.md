# 模板详情与评论治理

## 行为

- 模板详情取消“仅展示”状态徽标，近30天浏览放在正文描述后。
- 底部固定区第一行是点赞、收藏、分享、下载；第二行是“另存为图文笔记”和“做同款”。
- 另存图文笔记继续复用 `POST /api/v1/miniprogram/workbench/contents/from-template`：后端校验模板归属后转存私有媒体，不信任客户端图片 URL。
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
