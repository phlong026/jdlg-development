# 模板详情与评论治理

- 模板详情取消“仅展示”徽标，近30天浏览放到描述后。
- 底部固定区第一行为点赞、收藏、分享、下载；第二行为“另存为图文笔记”和“做同款”。
- 另存继续复用 `POST /api/v1/miniprogram/workbench/contents/from-template`。有个人内容创作权限的账号可另存所有已发布的模板广场作品，副本和媒体归当前账号的个人草稿。其他作者及平台作品标记为授权素材，并保留模板来源。付费模板在解锁前可另存公开预览，解锁后可另存原图。图片地址从服务器模板记录读取。
- 管理端无运营覆盖词时直接显示实际默认词，保存仍只写覆盖字段。
- 评论治理接口：`GET /api/v1/management/templates/:id/comments` 与 `DELETE /api/v1/management/templates/:id/comments/:comment_id`。
