# 工作台文档逐页预览

用户点击「我的内容」中的文档即可查看第一页，并随阅读进度加载后续页。预览使用已归档的私有 PDF、无宏 DOCX 或无宏 PPTX，新旧草稿均使用已有的原文件。

| 方法与路径（前缀为 `/api/v1/miniprogram/workbench`） | 响应 |
| --- | --- |
| `GET /contents/:id/document-preview` | 成功时按工作台 JSON 格式返回 `data.title` 和 `data.total_pages`。首次访问会生成第一页。 |
| `GET /contents/:id/document-preview/pages/:page` | 成功时直接返回 `image/jpeg` 和 `Cache-Control: private, no-store`。页码从 1 开始。 |

两个接口都要求工作台登录签名，按本次请求的账号及其可管理归属读取文档和附件。每页重新校验权限。草稿可以预览，原有文档发布限制继续适用。接口返回的页图适合查看图文排版，用户也可以选择「查看原文件」。

相同租户、原件与页码的预览图生成后会写入私有对象存储，重新打开时复用。转换失败可以重试。页码无效返回 400，权限不足或文档不可见返回 403 或 404，内容无法渲染返回 422，转换服务不可用返回 503。配置见[服务端说明](../../service/README.md)。
