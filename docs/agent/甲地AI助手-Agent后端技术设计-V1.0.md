# 甲地AI助手 Agent 后端技术设计 V1.0

> 文档状态：架构已确认，待专项评审
> 版本：V1.0
> 日期：2026-11-25
> 目标仓库：phlong026/jdlg-development
> 适用端：甲第灵光微信小程序、Go 后端、MySQL、Redis、腾讯 COS
> 本文范围：后端架构、数据模型、API 契约、执行状态机、计费与安全、研发拆分和验收标准
> 明确边界：本 PR 仅提交技术设计文档，不包含业务代码、数据库迁移或生产配置变更。

---

## 1. 项目目标与产品流程

甲地AI助手不是一个只返回文本的普通聊天窗口，而是一套以任务为中心、以对话为交互方式、以工具调用为执行手段的 Agent 系统。

### 1.1 用户主流程

1. 用户在小程序首页的「甲地AI助手」输入框输入自然语言要求。
2. 用户可以不上传文件，也可以添加 PDF、图片等附件。
3. 用户点击发送，后端创建或复用 Conversation，并创建一个独立 Run。
4. 前端立即跳转到 Agent 任务详情页，不等待模型或生图任务执行完成。
5. 详情页展示用户原始要求、附件、执行步骤、任务状态和生成成果。
6. Agent 根据任务需要调用已注册的业务工具。第一阶段优先调用现有 AI 生图能力。
7. 任务完成后，用户可以保存成果、查看大图或继续修改。
8. 每次继续修改都创建新的 Run，但仍属于同一个 Conversation，并保留成果版本关系。
9. 用户从「历史记录」进入 Conversation，可以恢复之前的任务和成果。

### 1.2 第一阶段业务闭环

**PDF + 参考图片 → Responses API 理解资料 → 结构化设计需求 → 调用现有 AI 生图 → 任务详情页展示成果 → 同一会话继续修改。**

第一阶段支持：
- 纯文本任务（无附件）。
- PDF 文件输入。
- JPG/JPEG、PNG、WebP 图片输入。
- 单次任务多个附件。
- 一个 Conversation 内多次修改。
- 图片成果版本管理。
- 任务历史、进度恢复、取消和失败重试。

第一阶段暂不承诺：
- DWG/DXF 图纸的精确尺寸识别。
- Word/PPT/Excel 中所有嵌入图片和图表的原样理解。
- 语音输入、语音对话。
- 任意外部系统操作。
- 自动执行合同签署、付款、客户数据修改等高风险操作。
- 多 Agent 自主协作。

---

## 2. 当前仓库基线审计

审计基线：main 分支提交 573237558495fd9dc883d7aa8390fb2dd366c6af。

### 2.1 已有能力

| 现有模块 | 当前职责 | Agent 复用策略 |
|---|---|---|
| service/route/ai_chat_stream.go | 文本聊天、SSE、供应商协议适配 | 复用 SSE 经验；不直接承担 Agent 主调度 |
| service/route/ai.go | AI 绘画、任务创建、图片上传、任务状态 | 抽取可复用生图提交服务 |
| service/model/ai_task.go | ai_tasks 数据模型、任务查询和领取 | 继续作为生图子任务体系 |
| service/component/ai_task_processor.go | 定时领取待处理 AI 任务并提交请求池 | 参考其轮询和处理器模式，新增 Agent 专用处理器 |
| service/model/oss_file.go | COS 文件元数据 | 继续作为文件元数据基础 |
| miniprogram/pages/chat/chat.ts | 聊天、流式消息、任务轮询 | 参考消息和 SSE 处理，不直接承载 Agent 成果工作区 |
| miniprogram/pages/aigenerate/aigenerate.ts | 参考图上传、生图任务提交 | 复用上传和任务提交交互 |
| miniprogram/pages/generatedetails/generatedetails.ts | 生图结果、轮询、预览、保存 | 复用图片成果展示能力，不直接替代 Agent 详情页 |

### 2.2 已确认的技术缺口

1. 当前 ChatStreamRequest 的消息内容为字符串，Responses 分支主要构造 input_text。
2. 当前流式解析主要处理 output_text 增量，没有完整实现 function_call、function_call_output 的执行闭环。
3. 当前 /ai/upload-reference-image 仅处理图片，限制 10MB，不支持 PDF。
4. 当前 ai_tasks 以单个 AI 任务为核心，不具备 Conversation、Run、Message、Step、Artifact 的完整关系。
5. 当前 ai_api_config 没有独立的前端模型目录和 model_id 映射。
6. 当前首页 PR #68 已完成输入框和本地附件选择，但上传、创建 Agent Run、历史记录、模型配置和发送接口仍未接入。
7. 当前生图扣费逻辑主要在 AI 绘画请求处理流程中，尚未抽成可由普通生图入口和 Agent 工具共同调用的领域服务。

### 2.3 现有路由与权限接入点

当前小程序 AI 路由在 service/route/index.go 中挂载到 miniprogramAI 分组，该分组使用 TokenAuthRequired 和 MiniprogramBannedBlock。

Agent 路由应注册到同一受保护分组，复用现有登录、封禁拦截和设备签名体系。所有 Conversation、Run、Attachment、Artifact 查询必须按当前 user_id 做数据范围校验，不能只依赖 task_no 不可猜测。

### 2.4 现有任务处理器的边界

AITaskProcessor 负责 ai_tasks 中的 AI 绘画等子任务。Agent 不能直接把自身 Run 塞入 ai_tasks 队列，否则会与现有 scene 分发、扣费、任务状态和请求池逻辑混在一起。

最终采用：
- agent_runs：整个 Agent 任务。
- ai_tasks：Agent 调用 AI 生图时创建的子任务。
- Agent Run 负责等待和消费子任务结果。

---

## 3. 架构决策记录（ADR）

### ADR-001：Conversation 与 Run 分离

**决定：** 一个 Conversation 可以包含多个 Run；每次用户发送或继续修改都创建一个新的 Run。

理由：
- 详情页以 Run 为单位显示执行过程。
- 历史记录以 Conversation 为单位组织。
- 同一会话内可以保留多个结果版本。
- 单次任务失败或取消，不会破坏之前已完成的成果。

### ADR-002：内部数据库是唯一业务事实源

**决定：** Conversation、消息、任务、步骤、附件、成果、费用均以甲地灵光自己的 MySQL/COS 为准。

不将 OpenAI Conversations API 作为唯一会话存储。OpenAI Response ID 仅作为本次模型调用的追踪信息或临时上下文信息，不能替代内部会话和任务记录。

第一阶段优先采用 Responses API 的 store=false，并由后端从内部消息、结构化设计摘要和当前附件重新构造输入上下文。单次 Run 内发生 Function Calling 时，必须保留模型返回的工具调用上下文，以便将 function_call_output 正确提交回模型；该上下文加密保存、仅用于执行恢复，不展示给用户。

### ADR-003：Agent 自有异步调度器

**决定：** 新增 AgentRunProcessor，独立于 AITaskProcessor。

- 创建 Run 的 HTTP 请求只负责校验、落库、入队并返回 task_no。
- 后台处理器负责读取文件、调用 Responses API、执行工具、等待子任务和完成结果整理。
- 任务步骤与事件先持久化，再通知前端。
- 前端断线后通过任务快照和事件序号恢复。

### ADR-004：工具白名单，不允许模型直接访问业务系统

**决定：** Responses API 只返回 Function Call 意图；工具执行始终由 Go 后端 Tool Registry 完成。

模型不得提供任意 URL、用户 ID、数据库 SQL、COS object_key 或 API endpoint。工具参数只能引用当前 Run/Conversation 已授权的 attachment_id、artifact_id 等资源标识，后端必须再次验证所有权和可用状态。

第一阶段只开放 generate_image 工具。

### ADR-005：复用现有 AI 生图任务，不复制生图系统

**决定：** 将现有 AI 绘画任务提交和计费流程抽成可复用的 AIDrawService。

普通 /ai/draw 和 Agent 的 generate_image 工具都调用同一服务。Agent 不允许通过 HTTP 回调自身 /ai/draw，也不能自行重复实现供应商选择、灵石扣减、退款、COS 存储和任务轮询。

### ADR-006：模型显示名称与真实模型 ID 分离

**决定：** 首页显示的「6 Pro」是公开模型代码对应的展示名称，不是后端硬编码的真实模型 ID。

前端通过 GET /agent/models 获取可用模型。创建 Run 时提交 model_code，后端解析到 provider_code、model_id、API 配置和能力范围。

### ADR-007：第一阶段不把 Eino 作为生产硬依赖

**决定：** 生产主链路采用自建 Responses API Adapter、AgentRunProcessor 和 Tool Registry。Eino 单独做技术验证，验证结果通过专项评审后再决定是否引入。

---

## 4. 总体架构

~~~mermaid
flowchart TD
    A["小程序首页：甲地AI助手"] --> B["Agent API Gateway"]
    B --> C["附件服务 / COS / oss_files"]
    B --> D["Conversation & Run Service"]
    D --> E["agent_runs：持久化任务队列"]
    E --> F["AgentRunProcessor"]
    F --> G["Responses API Adapter"]
    G --> H["OpenAI Responses API"]
    H --> I["Function Call"]
    I --> J["Tool Registry"]
    J --> K["AIDrawService"]
    K --> L["ai_tasks 子任务"]
    L --> M["现有 AITaskProcessor"]
    M --> N["AI 生图供应商"]
    N --> O["COS 成果文件"]
    O --> P["agent_artifacts"]
    F --> Q["agent_run_events"]
    Q --> R["SSE 事件流"]
    R --> S["Agent 详情页"]
    P --> S
~~~

### 4.1 服务职责

| 服务 | 职责 |
|---|---|
| Agent API Gateway | 认证、签名、参数校验、幂等、权限 |
| AgentAttachmentService | 文件校验、COS 上传、附件关联、清理 |
| AgentConversationService | 会话创建、标题、消息、历史列表 |
| AgentRunService | Run 创建、状态转换、取消、快照 |
| AgentRunProcessor | 异步领取任务、恢复执行、调用模型和工具 |
| ResponsesAdapter | Responses API 请求、SSE 解析、Function Calling |
| ToolRegistry | 工具注册、Schema、参数验证、权限校验、执行 |
| AIDrawService | 复用现有绘画任务、计费、退款和成果生成 |
| AgentEventService | 事件序号、持久化、SSE 断线续传 |
| AgentUsageService | Token 用量、模型成本和调用记录 |

### 4.2 运行时原则

- 不在小程序请求连接中等待完整 Agent 任务。
- 不在内存中保存唯一任务状态。
- 任何阶段的状态变化先写 MySQL，再发布事件。
- Worker 重启后可以从数据库恢复未完成任务。
- 工具调用必须幂等。
- Agent 内部错误、供应商错误和用户可见错误分层处理。
- 模型内部推理内容不向前端展示；前端只展示业务步骤、状态和成果。

---

## 5. Responses API 与文件处理设计

### 5.1 PDF 输入

Responses API 的 input_file 支持 PDF。PDF 处理会把提取的文字和页面图像一起提供给支持图像输入的模型。

建筑设计需求 PDF 建议：
- 默认 detail=high，优先保证小字、图纸和标注的视觉细节。
- 普通文本型 PDF 可按模型能力和成本选择 auto/low。
- 单次请求所有文件总量必须控制在 API 限制内；官方文档当前说明单个文件低于 50MB、请求内文件总量不超过 50MB。
- 平台自身建议设置更低的可配置上传上限，第一阶段建议 PDF 单文件不超过 20MB、图片单文件不超过 10MB、单次附件总量不超过 40MB。此为平台限额建议，不是 OpenAI API 的官方限额。

### 5.2 图片输入

图片通过 input_image 传入。优先从 COS 读取文件，由后端构造受控的 data URL 或使用受控文件 ID；不允许模型自行拼接外部图片地址。

### 5.3 Office 文件

Responses API 对非 PDF 文档（如 DOCX、PPTX、TXT）主要抽取文本，不会自动把其中嵌入的图片和图表提取进模型上下文。

因此第一阶段正式支持 PDF、图片、TXT/MD。DOCX/PPTX/XLSX 在完成解析与转换专项验证前，不承诺完整保留图表和嵌入图片。需要图表视觉保真时，后续应增加文档转 PDF 或页面渲染流程。

### 5.4 COS 与 OpenAI 文件生命周期

- 腾讯 COS 是平台原始附件和成果的主存储。
- oss_files 保存基础文件元数据。
- agent_attachments 保存附件与 Conversation/Run 的业务关联。
- 对符合请求体限制的文件，优先使用 file_data/base64 随 Responses 请求发送，减少额外 OpenAI 文件存储。
- 如果使用 OpenAI Files API，purpose 使用 user_data；记录 file_id，并在任务完成或失败清理策略触发后删除 OpenAI 文件。
- 不把长期 COS 公共 URL 暴露给模型或前端。
- OpenAI API 默认不使用 API 数据训练模型，但默认滥用监控日志可能保留最长 30 天；Zero Data Retention 需符合资格并经 OpenAI 批准，不能在产品宣传中默认承诺。

### 5.5 会话上下文与数据保留

第一阶段：
- 不创建 OpenAI Conversations。
- Responses 请求设置 store=false。
- 不使用 previous_response_id 作为内部会话唯一依据。
- 每次新 Run 从内部 Message、设计摘要、当前附件和必要成果版本重建上下文。
- 当前 Run 内 Function Calling 循环保存模型返回的必要 response output items 和 tool outputs；加密保存，不向 UI 暴露。
- Run 完成后保留结构化设计摘要、最终回复和成果关联；清理临时 provider context。
- 长会话通过结构化摘要压缩上下文，不无限拼接历史消息。

第一阶段不使用 OpenAI Background Mode。该模式会临时存储响应数据，即使请求设置 store=false 也会临时保留；当前由自有 AgentRunProcessor 管理异步任务，避免增加额外的上游状态和数据保留边界。

---

## 6. Agent 执行状态机

### 6.1 Run 状态

| 状态 | 含义 | 是否终态 |
|---|---|---|
| queued | 已创建，等待 Worker 领取 | 否 |
| validating | 校验模型、附件和权限 | 否 |
| preparing_files | 准备文件输入 | 否 |
| understanding | Responses API 正在理解和规划 | 否 |
| waiting_tool | 模型已请求工具，等待执行 | 否 |
| executing_tool | 业务工具正在执行 | 否 |
| waiting_child_task | 等待现有 AI 子任务 | 否 |
| finalizing | 工具结果已返回，模型正在组织最终回复 | 否 |
| retry_waiting | 可恢复错误，等待重试 | 否 |
| completed | 任务成功完成 | 是 |
| failed | 不可恢复失败或重试耗尽 | 是 |
| cancel_requested | 已收到取消请求 | 否 |
| cancelled | 已取消 | 是 |

### 6.2 Step 状态

Step 使用 pending、running、completed、failed、skipped。

第一阶段固定业务步骤：
- read_files：读取资料。
- understand_requirements：理解需求。
- generate_image：生成效果图。
- finalize_result：整理最终结果。

这些步骤由后端状态机维护，不直接展示模型内部推理过程。

### 6.3 状态转换规则

~~~text
queued
  -> validating
  -> preparing_files
  -> understanding
  -> waiting_tool
  -> executing_tool
  -> waiting_child_task
  -> finalizing
  -> completed

任意可恢复错误 -> retry_waiting -> 原步骤继续
任意不可恢复错误 -> failed
用户取消 -> cancel_requested -> cancelled
~~~

允许一次 Run 内多次进入 waiting_tool/executing_tool，但第一阶段设置最大工具调用次数（建议 3 次，后台可配置），并关闭并行工具调用，确保工具执行顺序、计费和结果版本可控。

### 6.4 Worker 可靠性

agent_runs 至少包含：
- attempt_count
- lease_owner
- lease_until
- heartbeat_at
- cancel_requested
- next_retry_at
- last_error_code
- last_error_message

Worker 使用数据库事务领取 queued/retry_waiting 任务，领取后设置租约。租约过期可重新领取。每个状态转换必须有合法前置状态，避免两个 Worker 同时执行同一 Run。

---

## 7. 数据库设计

### 7.1 新增表清单

| 表名 | 用途 |
|---|---|
| agent_conversations | 用户长期会话 |
| agent_runs | 一次完整任务执行 |
| agent_messages | 用户消息、助手可见回复 |
| agent_run_steps | 执行步骤和工具调用记录 |
| agent_attachments | 附件与会话/Run 关联 |
| agent_artifacts | 图片、文档等生成成果及版本 |
| agent_run_events | SSE 可恢复事件 |
| agent_model_catalog | 前端模型目录与实际模型映射 |
| agent_model_usage | 每次 Responses 调用的 Token 和成本记录 |

继续复用：
- oss_files：COS 文件基础元数据。
- ai_tasks：图片生成等子任务。
- user_orders / stone_records：现有灵石消费与退款账本。
- ai_api_config：供应商连接、API Endpoint、Key 等配置基础。

### 7.2 表字段建议

#### agent_conversations

| 字段 | 类型建议 | 说明 |
|---|---|---|
| id | BIGINT | 主键 |
| conversation_no | VARCHAR(32) | 对外会话编号，唯一 |
| user_id | BIGINT | 所属用户 |
| title | VARCHAR(128) | 会话标题 |
| summary_json | JSON/LONGTEXT | 结构化上下文摘要 |
| last_run_id | BIGINT | 最近一次 Run |
| status | VARCHAR(24) | active/archived/deleted |
| last_message_at | DATETIME | 最近消息时间 |
| created_at/updated_at | DATETIME | 时间 |

索引：unique(conversation_no)、(user_id,last_message_at)、(user_id,status)。

#### agent_runs

| 字段 | 类型建议 | 说明 |
|---|---|---|
| id | BIGINT | 主键 |
| task_no | VARCHAR(32) | Run 编号，唯一 |
| conversation_id | BIGINT | 所属会话 |
| user_id | BIGINT | 所属用户，冗余用于权限和索引 |
| parent_run_id | BIGINT NULL | 继续修改时关联上一 Run |
| model_code | VARCHAR(64) | 前端模型代码 |
| provider_code/model_id | VARCHAR(64/128) | 实际调用供应商和模型快照 |
| status | VARCHAR(32) | Run 状态 |
| current_stage | VARCHAR(64) | 当前步骤 |
| user_prompt | TEXT | 原始用户要求 |
| design_brief_json | LONGTEXT | 结构化设计需求 |
| context_ciphertext | LONGTEXT NULL | 当前 Run 临时模型上下文，加密 |
| idempotency_key | VARCHAR(64) | 客户端请求幂等键 |
| attempt_count | INT | 执行次数 |
| lease_owner/lease_until | VARCHAR/DATETIME | Worker 租约 |
| heartbeat_at/next_retry_at | DATETIME | 心跳和下次重试时间 |
| cancel_requested | TINYINT | 取消标志 |
| input_tokens/output_tokens | BIGINT | 汇总用量 |
| estimated_cost_microusd | BIGINT | 模型成本估算，微美元 |
| error_code/error_message | VARCHAR/TEXT | 脱敏错误 |
| started_at/completed_at | DATETIME | 开始和完成时间 |
| created_at/updated_at | DATETIME | 时间 |

索引：unique(task_no)、unique(user_id,idempotency_key)、(status,next_retry_at)、(user_id,created_at)、(conversation_id,created_at)。

#### agent_messages

保存用户和助手可见消息，不保存模型内部推理文本。

核心字段：
- id
- conversation_id
- run_id
- user_id
- role（user/assistant）
- message_type（text/structured/status）
- content_text
- content_json
- sequence_no
- created_at

索引：unique(conversation_id,sequence_no)、(run_id,sequence_no)、(user_id,created_at)。

#### agent_run_steps

核心字段：
- id、run_id、step_code、step_name、step_order
- status、progress
- tool_name、tool_call_id
- tool_arguments_json（脱敏后）
- tool_result_summary
- child_task_no
- started_at、completed_at
- error_code、error_message

tool_call_id 必须唯一，作为一次模型工具调用的幂等标识。工具参数中不保存密钥、长期签名 URL 或不必要的文件正文。

#### agent_attachments

核心字段：
- id、attachment_no、user_id
- conversation_id、run_id
- oss_file_id
- file_name、mime_type、file_size、sha256
- file_kind（pdf/image/text）
- parse_status
- openai_file_id（可空，临时使用）
- openai_file_deleted_at
- created_at、deleted_at

附件查询必须同时校验 user_id、conversation_id 和当前 Run 的引用关系。

#### agent_artifacts

核心字段：
- id、artifact_no、conversation_id、run_id、user_id
- parent_artifact_id（版本来源）
- artifact_type（image/document/spreadsheet/text）
- version_no
- oss_file_id、object_key
- child_ai_task_no
- title、description、metadata_json
- status、created_at

一个 Conversation 可有多个成果；同一修改链通过 parent_artifact_id 建立版本关系。

#### agent_run_events

核心字段：
- id、run_id、event_seq
- event_type、payload_json
- created_at

唯一索引：unique(run_id,event_seq)。事件按序号追加，不允许客户端自行修改事件。

#### agent_model_catalog

核心字段：
- id、model_code、display_name
- provider_code、api_config_id、model_id
- capability_json（text/image/pdf/function_call）
- is_enabled、is_default、sort_order
- input_price_per_million、output_price_per_million
- currency、created_at、updated_at

前端只拿到 model_code、display_name 和能力信息，不返回 API Key、真实 Endpoint 或供应商密钥。api_config_id 指向 ai_api_config 的供应商连接配置；现有 GetByTaskType 只选择单个 active 配置，Agent 必须增加按配置 ID 或 task_type + provider_code 的明确查询方法，不能误用单 active provider 语义。现有 ai_api_config 的 api_key 字段需要在 A03 专项评审中确认加密存储、访问审计和轮换方案；任何情况下都不得返回前端或写入普通日志。

#### agent_model_usage

核心字段：
- id、run_id、user_id、request_seq
- provider_code、model_id、response_id
- input_tokens、output_tokens、cached_input_tokens
- estimated_cost_microusd、currency
- request_status、error_code、created_at

unique(run_id,request_seq)，用于记录一次 Run 内的每次模型调用。不能只在 Run 结束时记录总 Token，否则无法定位多轮工具调用的成本。

### 7.3 对现有表的增量调整

ai_tasks 增加可空 agent_run_id、agent_tool_call_id；agent_tool_call_id 建立唯一索引，用于 Agent 工具调用和子任务关联。

user_orders 增加可空业务幂等键，Agent 生图扣费使用稳定幂等标识。灵石扣减需要增加支持幂等键的服务方法，避免 Worker 重试造成重复扣费。

这些改动必须通过独立 SQL 增量迁移和回归测试，不得直接修改或删除历史任务。

---

## 8. Tool Registry 与第一阶段工具契约

### 8.1 第一阶段工具

只注册 generate_image。

工具输入建议：

~~~json
{
  "design_brief": {
    "building_type": "villa",
    "floors": 2,
    "style": "modern_chinese",
    "exterior_material": "light_stone",
    "roof": "dark_grey_tiles",
    "preserve_structure": true
  },
  "reference_attachment_ids": ["att_xxx"],
  "source_artifact_id": null,
  "generation_mode": "text_to_image",
  "aspect_ratio": "16:9",
  "generate_count": 1,
  "user_instructions": "根据资料生成现代中式别墅外观效果图"
}
~~~

后端必须验证：
- attachment_id 属于当前用户和当前会话。
- source_artifact_id 属于当前用户和当前会话。
- 生成数量、画布比例、场景和模型在白名单范围内。
- prompt 长度、图片数量和文件大小满足配置。
- 不允许模型提交任意图片 URL、COS object_key 或用户 ID。

### 8.2 工具执行流程

1. 接收 Responses API 的 function_call。
2. 校验工具名称和严格 JSON Schema。
3. 以 tool_call_id 创建/查找 agent_run_steps 记录。
4. 调用 AIDrawService，创建 ai_tasks 子任务。
5. 保存 child_task_no，并将 Run 标记为 waiting_child_task。
6. 由 AgentRunProcessor 查询子任务状态。
7. 子任务成功后创建 agent_artifacts，写入 COS/oss_files 关联。
8. 将工具结果和 artifact 摘要作为 function_call_output 返回 Responses API。
9. 模型完成最终回复，Run 转为 completed。

### 8.3 工具幂等与计费

一次 function_call 只能创建一个子任务、产生一次灵石扣减。

必须同时满足：
- tool_call_id 唯一。
- ai_tasks 子任务关联键唯一。
- 灵石扣减使用稳定 idempotency_key。
- user_orders 订单号/幂等键唯一。
- 子任务创建、扣费账本和关联记录有明确事务边界。
- Worker 崩溃重试时，优先读取已有工具执行记录和子任务，不重复扣费。

不得把「Responses API 重试」等同于「重新创建一笔生图任务」。

### 8.4 Responses 内置生图工具的定位

Responses API 也提供内置 image_generation 工具，可以作为未来直接生成图片的备选方案。第一阶段不同时启用内置 image_generation 和平台 generate_image，避免形成两套不同的生图供应商、计费、成果存储和版本逻辑。后续如需评估内置生图，必须单独比较输出质量、图片编辑能力、成本、数据保留和与现有 ai_tasks 的衔接方式。

---

## 9. API 契约

统一前缀：/api/v1/miniprogram/agent
统一响应格式沿用现有 {code,msg,data}。

### 9.1 GET /models

返回当前用户可用模型：

~~~json
{
  "code": 0,
  "msg": "success",
  "data": {
    "default_model": "gpt_pro",
    "models": [
      {
        "code": "gpt_pro",
        "display_name": "6 Pro",
        "capabilities": ["text", "image_input", "pdf_input", "function_call"]
      }
    ]
  }
}
~~~

### 9.2 POST /attachments

multipart/form-data：
- file：上传文件。
- conversation_id：可选。
- purpose：user_input。

返回 attachment_id、file_name、mime_type、file_size、preview_url、status。

上传成功只表示文件已保存到平台 COS，不表示 Responses API 已成功读取。

### 9.3 DELETE /attachments/:id

仅允许删除当前用户拥有且尚未被已完成 Run 固化引用的临时附件。已引用附件采用软删除/保留策略，避免历史任务详情无法恢复。

### 9.4 POST /runs

新建任务或在已有会话中继续修改。

请求：

~~~json
{
  "client_request_id": "uuid",
  "conversation_id": null,
  "prompt": "根据这份PDF和参考图片生成现代中式别墅效果图",
  "attachment_ids": ["att_pdf_001", "att_img_001"],
  "model_code": "gpt_pro",
  "source_artifact_id": null
}
~~~

响应：

~~~json
{
  "code": 0,
  "msg": "任务已提交",
  "data": {
    "conversation_id": "conv_xxx",
    "task_no": "agent_run_xxx",
    "status": "queued",
    "title": "别墅外观效果图"
  }
}
~~~

创建成功后前端立即跳转详情页。重复提交相同 client_request_id 时返回原 Run，不重复创建消息、任务或扣费。

### 9.5 GET /runs/:task_no

返回完整任务快照：
- conversation_id、task_no、title、status、current_stage。
- user_message 和 attachments。
- steps。
- artifacts（按版本排序）。
- 可见 assistant message。
- 错误信息和可重试标志。
- usage 摘要（仅返回允许用户查看的用量信息）。

服务端必须按 user_id 查询，不允许只按 task_no 取数据。

### 9.6 GET /runs/:task_no/events

SSE 事件流。支持 Last-Event-ID，事件序号从 agent_run_events.event_seq 读取。

事件类型：
- run.status
- step.updated
- message.delta
- attachment.processed
- artifact.created
- tool.started
- tool.completed
- run.completed
- run.failed
- run.cancelled

事件 payload 只包含前端展示所需信息，不包含原始 PDF 内容、API Key、完整内部提示词或模型内部推理。

### 9.7 POST /runs/:task_no/cancel

提交取消请求。queued/understanding 阶段可以快速取消；已提交的 AI 子任务需要尽力停止，并依据子任务真实状态执行原有退款规则。不能在子任务仍执行时提前向用户显示已取消。

### 9.8 GET /conversations

分页返回当前用户历史会话，包含 title、last_message_at、last_run_status、cover_artifact。

### 9.9 GET /conversations/:conversation_id

返回当前用户完整会话概要、消息、Run 列表和成果版本。大文件正文不随会话接口返回。

---

## 10. SSE 事件和详情页映射

### 10.1 事件示例

~~~text
id: 1
event: run.status
data: {"status":"preparing_files"}

id: 2
event: step.updated
data: {"step":"read_files","status":"completed","label":"读取资料"}

id: 3
event: step.updated
data: {"step":"understand_requirements","status":"completed","label":"理解需求"}

id: 4
event: step.updated
data: {"step":"generate_image","status":"running","label":"生成效果图"}

id: 5
event: artifact.created
data: {"artifact_id":"art_xxx","type":"image","version":1}

id: 6
event: run.completed
data: {"task_no":"agent_run_xxx","status":"completed"}
~~~

### 10.2 前端页面职责

- 首页：空态输入、附件选择、模型选择、发送。
- 详情页：用户原始要求、附件、执行步骤、结果、保存、继续修改。
- 历史页：Conversation 列表和最近成果。
- 详情页重新进入：先 GET 快照，再按 Last-Event-ID 订阅 SSE。
- SSE 断开：重新获取快照并从事件序号续传；无法续传时退回轮询。

建议新建独立 Agent 详情页，不直接复用 generatedetails 作为 Agent 工作区。generatedetails 仍负责传统 AI 绘画详情，Agent 详情页负责会话、步骤、多个工具成果和连续修改。

---

## 11. 计费与成本核算

### 11.1 第一阶段已确认规则

- Agent 理解、规划和最终回复：记录模型实际 Token 用量及估算 API 成本。
- Agent 不额外扣取 ai_chat_single 灵石，避免与现有绘画计费叠加。
- Agent 调用 generate_image：继续复用现有 ai_draw 价格和灵石扣减规则。
- 失败、取消和重试按照具体执行阶段结算，不能把模型调用失败、绘画任务失败和用户取消混为一种退款规则。
- 用户是否对纯文本 Agent 任务收费，后续单独确认，不在本设计中擅自新增收费。

### 11.2 成本记录

每次 Responses API 请求单独记录 input_tokens、output_tokens、cached_input_tokens、model_id 和价格快照。

Run 汇总成本 = 当前 Run 所有模型调用成本之和。生图供应商成本继续记录在现有 ai_tasks 成本字段中。

### 11.3 OpenAI API 组织与额度

Responses API 的调用费用记入 API Platform 组织，不应默认认为 ChatGPT 订阅额度会自动抵扣。OpenAI 当前提供符合条件的 ChatGPT Pro/Business 订阅用户领取 API credits 的机制，但需要满足资格条件，并主动将订阅关联到自己拥有的 API Organization。正式上线前必须确认实际使用的 API Organization、额度领取状态、余额、速率限制和支出上限；未完成绑定或额度耗尽时，应有明确的服务降级和告警。

后台后续可以按用户、模型、工具、Run、日期统计成本和失败率。

---

## 12. 安全与数据治理

1. 所有 Agent API 使用现有 TokenAuthRequired 和 MiniprogramBannedBlock。
2. Conversation、Run、Attachment、Artifact 必须按 user_id 做服务端数据隔离。
3. 不接受前端传入的真实 model_id、API Key、供应商 endpoint。
4. 工具执行使用 allowlist + 严格 JSON Schema + 后端业务校验。
5. 文件按扩展名、真实 MIME、文件签名、大小、数量进行校验；拒绝可执行文件和不支持格式。
6. PDF、图片、模型输入均可能包含提示词注入内容；文件正文只能作为不可信资料，不得覆盖系统规则或工具权限。
7. 模型不能自行访问数据库、任意网络地址、用户私有 COS 对象或管理端接口。
8. API Key 仅保存在服务端配置，不进入小程序、日志或 Run 事件。
9. 用户可见错误必须脱敏；原始错误仅写服务端日志。
10. 文件、OpenAI 临时 File、加密 provider context 均有清理策略和审计记录。
11. 不向用户展示模型内部推理文本。
12. OpenAI API 数据不用于训练的默认规则不等于零保留；默认滥用监控日志最长可保留 30 天。若未来要求更严格的数据保留，需要单独核对账户资格和 OpenAI 数据控制政策。
13. OpenAI 会对图片和文件输入进行安全扫描；若检测到潜在 CSAM 内容，可能触发人工审核保留例外，即使组织启用了更严格的数据保留控制，也不能宣传为绝对零保留。应在隐私说明和文件上传政策中明确遵循供应商规则。

---

## 13. 开源复用与技术选型

### 13.1 OpenAI 官方 Go SDK

仓库：https://github.com/openai/openai-go

可复用：
- Responses API 请求和响应类型。
- Function Calling。
- SSE 流式事件。
- Token Usage。
- 文件输入类型。

当前官方 README 的 v3.107.0 要求 Go 1.26 或更高；仓库 service/go.mod 当前声明 Go 1.25.0，CI workflow 使用 Go 1.27.2。生产构建工具链尚需在开发前核实。

选型：
- 优先评估官方 SDK 当前稳定版本。
- 若生产构建工具链可升级到受支持的 Go 版本，则采用官方 SDK。
- 若短期不能升级，先使用标准库 HTTP 客户端封装 ResponsesAdapter。
- 不建议为了保持 Go 1.25 而长期锁定没有安全补丁保证的旧 SDK。

### 13.2 CloudWeGo Eino

仓库：https://github.com/cloudwego/eino

可复用：
- Agent / Tool 抽象。
- Graph / Workflow。
- Stream。
- Interrupt/Resume。
- Session、上下文管理和总结能力。

### 13.3 Eino OpenAI Responses 扩展

仓库：https://github.com/cloudwego/eino-ext/tree/main/components/model/agenticopenai

已核查当前实现：
- 提供 ResponsesModel。
- 支持 Responses API、流式响应和 Function Tools。
- 可将 UserInputFile、UserInputImage 转为 Responses input_file/input_image。
- ResponsesConfig 提供 Store、MaxToolCalls、ParallelToolCalls、EnableAutoCache 等配置。
- EnableAutoCache 会依赖上游 Response ID；本项目若验证数据保留方案，必须显式 Store=false，并关闭自动缓存。

当前该扩展的 go.mod 依赖 openai-go/v3 v3.44.0。其 Responses 文件和工具支持值得做 POC，但不能在没有版本、文件输入、store=false、任务恢复和计费测试的情况下直接成为生产依赖。

### 13.4 Eino Examples

仓库：https://github.com/cloudwego/eino-examples

优先参考：
- adk/intro/http-sse-service：Agent 事件映射到 SSE 的示例。
- adk/intro/session：跨轮 Session 状态管理。
- adk/intro/agent_with_summarization：长会话摘要。
- adk/human-in-the-loop：审批和人工确认模式。

结论：第一阶段生产主链路自建；Eino POC 独立验证。POC 重点比较工具调用完整度、Responses PDF/Image 输入、SSE 事件、Store=false、长任务恢复和上下文摘要。验证通过后再决定是否替换部分调度组件。

---

## 14. 研发任务拆分与 PR 顺序

每个 PR 只解决一个边界清晰的模块，独立开发、专项评审、独立测试。所有 PR 以 main 最新提交为基线，CI 全绿后合并。

| 编号 | 独立 PR | 主要内容 | 依赖 |
|---|---|---|---|
| A00 | 架构设计文档 | 本文、状态机、接口契约、验收标准 | 已完成设计 |
| A01 | Agent 数据模型 | 9 张 Agent 表、模型层、索引、迁移测试 | A00 |
| A02 | Agent 附件服务 | PDF/图片上传、COS、oss_files 关联、文件权限和清理 | A01 |
| A03 | Responses Adapter | 模型目录、按 api_config_id/provider_code 解析供应商、Responses 请求、PDF/Image 输入、Function Calling、SSE 解析、usage | A01 |
| A04 | Agent Run Processor | 持久化队列、租约、状态机、重试、取消、事件写入 | A01、A03 |
| A05 | Tool Registry + 生图工具 | 工具白名单、AIDrawService 抽取、ai_tasks 子任务、扣费幂等 | A01、A04 |
| A06 | Agent 查询与历史 API | Run 快照、Conversation 列表、事件续传 | A01、A04 |
| A07 | 小程序详情与历史页面 | Agent 详情页、事件订阅、成果版本、继续修改 | A06 |
| A08 | 首页输入接入 | 附件上传、模型列表、提交 Run、跳转详情 | A02、A03、A06 |
| A09 | 计费安全专项 | 成本对账、重复提交、越权、文件清理、退款 | A02-A08 |
| POC-01 | Eino 独立验证 | 不进入生产主分支的技术验证报告 | 可并行 |

### 14.1 PR 专项评审要求

- A01：数据库索引、外键/关联、软删除、幂等键、迁移可回滚。
- A02：文件 MIME、文件大小、COS 上传失败、越权、重复上传、孤儿文件清理。
- A03：Responses event 解析、function_call、function_call_output、PDF/Image、store=false、模型能力校验。
- A04：多 Worker 竞争、租约过期、重启恢复、事件顺序、SSE 断线续传。
- A05：子任务唯一性、灵石重复扣减、子任务失败退款、已有 ai_tasks 流程不回归。
- A06：用户数据隔离、分页、事件序号、任务快照一致性。
- A07：详情页加载、运行中刷新、完成结果、失败状态、版本回溯。
- A08：首页空态、无附件提交、多附件提交、上传失败、重复点击、跳转失败。
- A09：全链路成本、文件保留、删除、敏感日志、权限和并发。

---

## 15. 专项验收标准

### 15.1 主流程验收

1. 无附件输入纯文本任务，能创建 Conversation/Run 并进入详情页。
2. 上传一个 PDF，服务端能读取 PDF 文字和页面视觉信息。
3. 上传一张参考图片，Responses 能读取图片内容。
4. PDF + 图片 + 自然语言组合输入，能提取结构化设计需求。
5. Agent 能调用 generate_image，创建一个现有 ai_tasks 子任务。
6. 子任务完成后，Artifact 与 COS 文件正确关联。
7. 详情页显示读取资料、理解需求、生成效果图三个步骤。
8. 用户点击继续修改，创建同一 Conversation 下的新 Run。
9. 第二轮生成能引用上一版成果，生成 V2，不覆盖 V1。
10. 历史记录重新进入后，能还原用户要求、附件、执行状态和成果。

### 15.2 幂等与计费验收

- 同一 client_request_id 连续提交多次，只产生一个 Run。
- 同一 tool_call_id 重放，只产生一个子任务。
- Worker 在扣费前、扣费后、子任务创建后分别模拟崩溃，恢复后不能重复扣费。
- 生图失败按现有 AI 绘画退款规则处理。
- Agent 模型 Token 成本与生图供应商成本分开统计。
- Agent 纯文本任务在收费规则确认前不额外扣除灵石。

### 15.3 安全验收

- 用户 A 无法读取用户 B 的 Conversation、Run、Attachment、Artifact。
- 修改 task_no、attachment_id、artifact_id 均不能越权。
- 上传伪装 PDF、超限文件、危险格式被拒绝。
- 模型返回未知工具名时拒绝执行。
- 模型返回其他用户的 attachment_id/artifact_id 时拒绝执行。
- API Key、内部推理、内部文件地址和绕过下载权限的原图链接不会进入前端响应或普通日志。经用户归属校验的短时私有附件、水印预览 URL 可用于授权展示，不能写入普通日志。

### 15.4 稳定性验收

- Agent Worker 重启后 queued/processing 任务可恢复。
- SSE 断开后可以按 Last-Event-ID 续传。
- SSE 无法续传时通过快照恢复。
- 模型请求超时、文件解析失败、AI 子任务失败均有明确错误和可重试状态。
- 事件序号不重复、不倒退。
- 已完成 Run 不会因重复轮询被改回 running。
- 同一 Conversation 同时只允许一个活跃 Run，第一阶段通过数据库约束或服务层锁实现。

### 15.5 建筑业务验收

- PDF 中的层数、建筑风格、外墙材料、屋顶形式等信息能形成结构化设计需求。
- 用户明确要求保留结构时，工具参数必须保留 preserve_structure=true。
- 参考图片必须正确传给生图工具。
- 修改外墙颜色时，保留前一版成果并创建新版本。
- 对涉及精确尺寸、轴网、墙体位置的图纸，页面明确提示视觉模型输出不是可施工 CAD 精确成果；精确尺寸需后续 CAD/DXF 专项工具处理。

---

## 16. 数据库迁移与部署计划

1. A01 只新增表和可空字段，不删除或重写历史数据。
2. 新建 service/sql/agent_assistant_v1_up.sql；必要时提供 down SQL。
3. 在独立测试数据库验证迁移前后结构、索引、重复执行和回滚。
4. 生产部署前备份数据库，并核对 MySQL 版本、字符集、索引长度和锁表影响。
5. 第一阶段不把未验证的 Agent 迁移直接加入自动启动白名单。
6. 使用项目现有 migrate 命令和迁移记录表执行受控迁移。
7. 部署前确认生产 Go 构建工具链；CI 已使用 Go 1.27.2，但仓库 service/go.mod 当前声明 Go 1.25.0，生产编译环境仍需确认。
8. 先部署后端兼容接口，再发布小程序入口接入版本。
9. 灰度阶段限制模型、文件大小、每用户并发 Run 数和每日工具调用数。
10. 监控 Run 成功率、平均耗时、文件失败率、工具失败率、重复扣费、模型成本和未完成任务数量。

---

## 17. 主要风险与应对

| 风险 | 后果 | 控制措施 |
|---|---|---|
| Responses API 上下文过长 | 成本上升、请求失败 | 结构化摘要、上下文预算、只保留必要历史 |
| PDF 页面图像输入成本高 | 单次任务成本不可控 | PDF detail 配置、页数上限、文件大小限制 |
| 模型工具参数不可信 | 越权或错误业务操作 | Strict Schema、Tool Registry、服务端资源校验 |
| Worker 重试导致重复生图 | 重复扣费、重复成果 | tool_call_id 幂等、ai_tasks 关联键、扣费幂等 |
| SSE 断线 | 用户误以为任务丢失 | 持久化事件、快照、Last-Event-ID |
| OpenAI File 未删除 | 用户资料长期留存 | 尽量使用 file_data；File API 使用后删除并记录 |
| 图纸视觉识别误差 | 生成效果与尺寸/结构不一致 | 结构化需求校验，精确尺寸转 CAD 专项 |
| Eino 版本和缓存行为差异 | 生产上下文保留不符合预期 | 独立 POC、Store=false、关闭自动缓存 |
| 生产 Go 工具链不一致 | SDK 无法构建或运行 | 发布前确认工具链并做镜像构建验证 |

---

## 18. 第一阶段交付定义

第一阶段完成的标准不是「聊天接口能返回文字」，而是：

**用户从首页发起任务后，能够在详情页看到同一个 Run 的真实执行过程；Agent 能够读取 PDF 和图片，调用现有 AI 生图子任务，保存成果版本，并在同一 Conversation 中继续修改；任务在断线、刷新和 Worker 重启后仍可恢复，且不会重复扣费。**

第一阶段只有在主流程、幂等、权限、成本和恢复专项全部通过后，才允许开放给普通用户。

---

## 19. 参考资料

### 当前仓库

- [首页 Agent 输入入口](https://github.com/phlong026/jdlg-development/blob/main/miniprogram/miniprogram/pages/index/index.ts)
- [现有 AI 聊天流式接口](https://github.com/phlong026/jdlg-development/blob/main/service/route/ai_chat_stream.go)
- [现有 AI 生图与文件上传](https://github.com/phlong026/jdlg-development/blob/main/service/route/ai.go)
- [AI 任务模型](https://github.com/phlong026/jdlg-development/blob/main/service/model/ai_task.go)
- [AI 任务处理器](https://github.com/phlong026/jdlg-development/blob/main/service/component/ai_task_processor.go)
- [OSS 文件模型](https://github.com/phlong026/jdlg-development/blob/main/service/model/oss_file.go)
- [小程序路由与认证接入](https://github.com/phlong026/jdlg-development/blob/main/service/route/index.go)
- [服务 Go 模块版本](https://github.com/phlong026/jdlg-development/blob/main/service/go.mod)

### OpenAI 官方文档

- [Responses API](https://developers.openai.com/api/docs/guides/migrate-to-responses)
- [Function Calling](https://developers.openai.com/api/docs/guides/function-calling)
- [File Inputs / PDF](https://developers.openai.com/api/docs/guides/file-inputs)
- [Images and Vision](https://developers.openai.com/api/docs/guides/images-vision)
- [Streaming Responses](https://developers.openai.com/api/docs/guides/streaming-responses)
- [Conversation State](https://developers.openai.com/api/docs/guides/conversation-state)
- [Data Controls](https://developers.openai.com/api/docs/guides/your-data)
- [Background Mode](https://developers.openai.com/api/docs/guides/background)
- [Image Generation](https://developers.openai.com/api/docs/guides/image-generation)
- [API credits for ChatGPT subscribers](https://developers.openai.com/api/docs/guides/chatgpt-api-credits)

### 开源项目

- [OpenAI Go SDK](https://github.com/openai/openai-go)
- [CloudWeGo Eino](https://github.com/cloudwego/eino)
- [Eino OpenAI Agentic Responses Extension](https://github.com/cloudwego/eino-ext/tree/main/components/model/agenticopenai)
- [Eino Examples](https://github.com/cloudwego/eino-examples)

---

**设计结论：** 以内部 Conversation/Run/Step/Artifact 为业务核心，以 Responses API 为模型能力层，以 Tool Registry 为业务权限边界，以现有 ai_tasks 为生图子任务体系，以 MySQL/COS 为长期数据事实源。第一阶段不引入生产 Eino 依赖，不使用 OpenAI Conversations API 或 Background Mode 作为任务唯一状态来源。
