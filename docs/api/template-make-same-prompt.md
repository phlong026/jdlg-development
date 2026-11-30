# 做同款提示词

平台管理员在「管理后台 → 模板管理 → 编辑」设置单个模板的做同款提示词。配置仅用于后续任务，既有任务继续使用创建时保存的内容。清空配置后，服务沿用该模板原有的提示词和参考图规则。

| 接口 | 变更 |
| --- | --- |
| `GET /api/v1/management/templates/:id` | 仅启用的平台管理员收到 `make_same_prompt`。未配置时字段值为空字符串。此响应使用 `Cache-Control: no-store`。 |
| `PUT /api/v1/management/templates/:id` | 编辑提示词时同时发送 `make_same_prompt` 和 `expected_make_same_prompt`。后者是打开编辑器时读取的旧值。旧值已变化返回 409，重新打开编辑器后再保存。新值可为空，非空最多 8000 个字符。 |
| `GET /api/v1/miniprogram/templates/:id` | 可配置能力用 `has_make_same_prompt` 表示。该字段只返回布尔值。 |

普通小程序接口和任务回显按原有隐藏词规则处理管理员配置。已有的登录、模板发布范围、付费模板解锁及 AI 费用校验继续由服务端执行。仅展示且没有原始任务的模板，使用已公开的参考图和模板 ID 进入生成页。

生产已有库可先确认并应用 `service/sql/template_make_same_prompt_up.sql`。应用启动时也会初始化缺失的覆盖列。管理员未配置时此列为 NULL。回滚时先切回旧的管理台和小程序包，再恢复旧版后端并保留该列。后续若确需删列，先导出已配置的模板 ID 和覆盖内容，确认旧客户端和服务均已切回。
