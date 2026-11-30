# 模板详情与评论治理

- 模板详情取消“仅展示”徽标，近30天浏览放到描述后。
- 底部固定区第一行为点赞、收藏、分享、下载；第二行为“另存为图文笔记”和“做同款”。
- 另存继续复用 `POST /api/v1/miniprogram/workbench/contents/from-template`，由后端校验归属并转存私有媒体。
- 管理端无运营覆盖词时直接显示实际默认词，保存仍只写覆盖字段。
- 评论治理接口：`GET /api/v1/management/templates/:id/comments` 与 `DELETE /api/v1/management/templates/:id/comments/:comment_id`。
