# 甲第灵光后端服务

基于 Go + MySQL + Redis + Gin + SessionID 的后端服务，使用策略模式实现多种登录方式。

依赖要求 Go 1.26.0 或更高版本，当前 CI 使用已验证的 Go 1.27.2。生产构建应使用已修复安全问题的工具链；既往验证记录见 [Go 发布安全验证](../docs/customer-management/Go发布安全验证-20260916.md)。

## 模板交易和认证计费

首次付费解锁需确认灵石价格，付费同款出图还需要重试标识。免费、已购查询和能核实的重试仍可用。认证申请的费用随订单保存，核实退款后保留审核历史，冻结对应资格并转人工。提现入口仍处于维护状态。

- [模板解锁、分账和历史核对](docs/模板解锁与分账-20261227.md)
- [同款出图和重试规则](docs/模板同款生成交易-20261227.md)
- [认证、退款与提现的接口、迁移和回退](docs/认证审核与支付一致性-20261227.md)
- [充值会员的逐单凭据、退款复核与独立迁移](docs/RECHARGE_MEMBERSHIP_SNAPSHOTS.md)

## 模板建房预算的发布与历史咨询

只有正版本号且操作精确为 `publish` 或 `rollback` 的快照可供公开查询、咨询和历史回退。咨询按照客户实际查看的历史版本重新核对当前模板可见性、绑定和母版唯一性，不能取得已下架图片的最新报价。缺少绑定、母版编号冲突及其他无效报价均不生成线索。客户只咨询图片时仍可不带预算。

误占版本号的草稿原样留存，不作为已发布报价，也不能直接发布或回退到该行。管理员须明确保存新草稿后再发布。新版本使用已占用的最大编号加一，保持历史引用和并发保存冲突检查。正常保存的草稿沿用空版本号。

## 灵光助手附件

Agent 表通过 `./service migrate agent_assistant_v1_up.sql` 手动建立。附件接口不会自动建表；表结构或 COS 配置未就绪时返回 503。当前 CI 使用 Go 1.27.2、MySQL 8.4.7 验证。

| 接口 | 用途 |
| --- | --- |
| `POST /api/v1/miniprogram/agent/attachments` | 上传一个文件，返回 `attachment_id`、文件信息及 5 分钟预览地址 |
| `GET /api/v1/miniprogram/agent/attachments/:id` | 查询当前用户附件并更新预览地址 |
| `DELETE /api/v1/miniprogram/agent/attachments/:id` | 删除当前用户尚未被任务引用的附件 |

以上接口沿用小程序 token 验证与封禁账号检查，不要求补充头像和昵称。上传使用 multipart 字段 `file`，可选 `conversation_id`（公开会话编号）和 `purpose=user_input`。客户端提供的用户 ID、对象键或存储地址不作为授权依据。

支持 PDF（20 MiB）、JPEG/PNG/WebP（10 MiB）及 UTF-8 TXT/MD（2 MiB）。图片还限制为单边最多 8192 像素、总计最多 16,777,216 像素，防止解码时内存膨胀。上传请求正文总量最多 21 MiB，正文读取限时 45 秒，每进程同时处理两个上传请求。

原文件使用现有 COS 客户端和 `oss_files` 元数据，写入私有对象 ACL。配置前缀在上传前解析为完整对象键并持久化，后续读取和删除不依赖当前前缀。COS/CDN 的存储桶策略也需允许该对象路径使用私有访问；预览使用短时签名地址，数据库不保存永久公开地址。非图片文件使用附件下载响应。

未被任务引用的文件总量按用户限制为 200 MiB，上传失败及删除待重试的对象也计入占用。每 5 分钟清理一批临时记录：未使用的已上传文件保留 24 小时，中断的上传保留 1 小时；已被任务引用的文件不进入这项临时清理。删除先记录状态，再删除 COS 对象；失败时保留记录供后续重试。

Agent 专项数据库测试只接受显式配置的回环测试地址和 `jdlg_agent_test` 数据库名前缀，并创建、清理各自的随机测试库：

```bash
AGENT_MYSQL_TEST_DSN='root@tcp(127.0.0.1:3306)/jdlg_agent_test?parseTime=true' \
  go test -race -count=1 . ./agent ./model ./route -run 'TestAgent|TestAutoStartupMigrations'
```

## 灵光助手模型与 Responses（A03）

适配器锁定官方 `github.com/openai/openai-go/v3 v3.108.0`。使用独立 Responses service 和显式连接参数，不读取进程的默认 `OPENAI_*` 配置，不复用旧聊天接口的单 active 供应商回退。

| 接口 | 权限与行为 |
| --- | --- |
| `GET /api/v1/miniprogram/agent/models` | 小程序认证与封禁检查；只返回可用模型的 `model_code`、`display_name`、`capabilities` 和默认 code |
| `GET/POST /api/v1/management/ai/agent/providers` | 明确授予 `platform_admin` 的管理会话；查询、配置供应商连接 |
| `GET/POST /api/v1/management/ai/agent/models` | 同上；查询、配置模型目录和每百万 token 的 micro-USD 价格 |

连接复用 `ai_api_config`，固定 `task_type=ai_agent`、`protocol_type=openai_responses`，可独立启停多个供应商。旧聊天/生图的列表、探测和保存入口不能操作 Agent 连接，避免更改其现有供应商选择语义。模型按配置 ID 和供应商 code 精确查找；没有 ID 时只按唯一的 Agent provider code 查找，并在执行快照中冻结实际 ID。不自动添加模型或猜测真实 model ID；UI 名称与 API model ID 是两个字段。

### 密钥与配置

新的 Agent 连接**不把密钥明文写入数据库**。`secret_ref` 只接受 `env:AGENT_PROVIDER_KEY_<NAME>` 格式，真实值由部署 Secret 注入相应服务器环境变量。管理接口不接受 `api_key` 字段；读取只返回引用和是否已配置。旧 `ai_chat/ai_draw` 密钥存储方式未在此任务迁移，也不会被 Agent 读取。

轮换时由部署管理员更新对应 Secret 并滚动重启服务，同一引用下的轮换不改变 Run 的模型快照。供应商变更、引用变更和模型配置写操作经过既有管理审计，记录操作者、资源 ID、时间与结果，不记录请求体、密钥或文件内容。实际 Secret 的读取与轮换审计由部署 Secret 系统负责。不得把真实值写入配置示例、源码、命令历史或普通日志。

先通过管理会话保存一个禁用的供应商，再由部署管理员配置 Secret 并启用。请求示例不含真实密钥：

```json
{
  "provider_code": "openai_primary",
  "display_name": "主模型接口",
  "endpoint": "https://api.openai.com/v1/responses",
  "secret_ref": "env:AGENT_PROVIDER_KEY_PRIMARY",
  "enabled": false,
  "headers": {}
}
```

Endpoint 接受 HTTPS API base 或完整 `/responses` 地址，仅允许 443。代理、重定向、URL 凭证和查询参数被拒绝；连接实际解析出的 socket 必须为公共地址，防止 DNS 重新解析绕过检查。额外 header 仅接受 `OpenAI-Organization`、`OpenAI-Project`。启用供应商或模型前验证密钥引用已就绪；兼容网关是否支持完整文件输入、stateless reasoning 和 Responses SSE，仍需在测试环境用获准凭证验证，不能仅凭 endpoint 可访问就宣称兼容。

模型目录使用实际可访问的 `model_id` 和能力数组 `text`、`image_input`、`pdf_input`、`function_call`。PDF 必须同时声明图片输入能力。`is_default` 最多一个且必须启用；价格字段均是**每百万 token 的 micro-USD**，例如 1 美元/百万 token 对应 `1000000`。缓存输入从总输入中扣除后按独立价格计算，按单次请求向上取整到 micro-USD。

### 请求、响应与用量边界

请求显式 `store:false`、`parallel_tool_calls:false`、SDK 重试次数为 0。PDF 和图片使用归属校验后的 data URL；TXT/MD 作为用户资料文本输入，不能提升为系统指令。一次最多 5 个附件、原始文件总计 40 MiB、编码后请求最多 64 MiB。普通请求默认 120 秒；SSE 总量最多 8 MiB，原始 output 最多 4 MiB，可见文本最多 256 KiB。

只转发 `response.output_text.delta` 的可见文本，工具参数不会随着增量执行。必须收到有效 `response.completed` 才认为模型完成；EOF、缺失终态、failed 和 incomplete 都不能当成功。完整 output item 保留顺序和未知扩展字段，包括加密 reasoning，交由后续 Run 层加密保存；不得透传给前端。工具结果按 `call_id` 配对；工具声明由注册表提供（见下一节），实际执行由各工具运行时负责，生图为 A05。

HTTP 429 等已知拒绝与请求断流的“结果不确定”分别处理，SDK 不自动重发潜在已计费请求。有效 usage 记录 input/cached/output token、请求价格快照及 response ID；缺失用量明确标记 `usage_unknown`，不能记为已确认零成本。`agent_model_usage` 的 `(run_id,request_seq)` 重放必须内容一致；单次插入与 Run 累计成本在同一事务中完成。

### 工具注册表与单轮预算

工具统一注册在 `ToolRegistry`：注册表决定模型能看到哪些工具、按工具名分发调用，并给执行进度里的工具步骤命名（步骤码形如 `generate_image_2`，序号是本轮的工具调用序数，最多 13）。`Enable` 只决定**新任务**拿到的工具；任务在创建时把工具定义冻结进加密上下文，之后即使开关关闭，进行中的任务仍按冻结的定义执行。工具被注销或定义改变时，进行中的任务暂停等待，不会带着不一致的工具继续跑。

单轮预算按任务冻结的工具集决定，所以改配置或关开关都不会改变进行中任务的限额。只带 `generate_image`（或没有工具）的任务沿用上线时的限额：6 次模型请求、3 次工具调用、2 次限流重试、单次输出 4096 token。带其他工具的任务读取下表配置；非法值回落默认，超过上限的值被截断，配置错误不会解除限制。

| 环境变量 | 默认 | 范围 | 说明 |
| --- | --- | --- | --- |
| `AGENT_RUN_MAX_MODEL_REQUESTS` | 16 | 1–64 | 每轮模型请求上限（含工具内部的模型调用） |
| `AGENT_RUN_MAX_TOOL_CALLS` | 12 | 1–13 | 每轮工具调用上限；13 = 详情页 16 步减去 3 个固定步骤 |
| `AGENT_RUN_MAX_OUTPUT_TOKENS` | 8192 | 1–32768 | 单次模型调用的输出上限 |
| `AGENT_RUNS_PER_USER_ACTIVE` | 2 | 1–100 | 每人同时进行的任务数 |
| `AGENT_RUNS_PER_USER_DAY` | 20 | 1–100000 | 每人每天的任务数 |
| `AGENT_WORKER_COUNT` | 2 | 1–8 | 处理任务的 Worker 数 |

工具内部发起的模型调用（识图、定风格等）通过 `ModelCaller` 走同一个流式通道，以严格的 JSON Schema 约束输出，并计入本轮的请求预算。每次请求发送前先在加密上下文里登记一条「用量未知」的事实，返回后换成真实用量再记账；进程崩溃时只会补记这两者之一，不会多记也不会漏记。同步执行的工具按注册表里的时限运行（默认 30 秒，最长 15 分钟）。

任务进展存在会话级新表 `agent_tasks` 里（迁移 `agent_tools_v1_up.sql`，人工执行：`./applinux migrate agent_tools_v1_up.sql`，不进启动白名单）。每个会话一行，分目标、风格卡、页面与房间清单、文档、计数五个分区，由写入它的工具定义各自的结构，每个分区不超过 64 KiB 的合法 JSON。工具通过 `ToolInvocation.Tasks` 以本轮任务的身份（用户、会话、租约）写入，版本每次加一，持有过期副本的写入被拒。带生图以外工具的任务在每轮开始时读取任务进展，拼成不超过 8 KiB 的一段文字放在本轮需求之后带给模型；放不下的分区会被省略并点名。读取失败时任务等待重试，不判失败。

工具产出的图片（拆出来的页面、识别用的局部图、生成结果的预览）不进加密上下文，也不发给用户：工具通过 `ToolInvocation.Assets` 把文件存进对象存储的 `agent/internal/{用户}/{会话}/{内容哈希}.png` 目录（私有读写，单文件不超过 10 MiB），在 `ToolOutcome.Images` 里只交回引用。处理器把引用作为一条紧跟工具结果的消息记进上下文，发请求时才读回字节展开成图片；单次请求最多 20 张、合计不超过 24 MiB，且与其它内容共用 40 MiB 的原始输入预算，放不下的图片换成「已省略」的文字说明，对象不存在或与引用不符的换成「读取失败」。存储暂时读不到时任务等待重试（`internal_assets_unavailable`），不判失败；工具交回别的会话的引用时任务按 `tool_result_invalid` 暂停。同一次占用内每个文件只读一次。

内部文件也可以作为绘图参考。`AIDrawAgentGuard.InternalReferences` 随子任务一起冻结在 `ai_tasks.request_payload` 的 `agent_reference_objects` 里，重放时清单必须完全一致，否则按另一个请求处理、不重复扣费。创建子任务时逐个核对引用属于本用户本会话，并且与上传图、选定来源合计不超过五张，不满足的在扣费前拒绝；派发时按「选定来源 → 内部文件 → 上传图」的顺序读回，归属计划 `OwnedPlan` 会再次核对清单与归属。`generate_image` 接收 `internal_references`。受管设计清单的每项绑定一份已核对的图纸或房间裁切范围。

额外工具通过 `AGENT_TOOLS_ENABLED`（逗号分隔的工具名）打开；留空时仅注册默认绘图能力。工具的注册与 `Enable` 分开：没注册的工具即使写在开关里也不会提供给模型。Ghostscript 页面渲染器由 `AGENT_PDF_GS`（绝对路径）提供，只有启用 `read_document` 且该变量有效时才注册拆分文档工具；本机无 Ghostscript 时工具不可用，不影响其余流程。

拆分文档工具把 PDF 每页渲染成图片、提取带坐标的文字层，图片以内部引用交回（加密上下文只存引用），文字只用于识别房间名。每次最多处理 20 页，页面预览长边最多 1024 像素；Ghostscript 在独立临时目录、默认安全模式、绝对路径下运行，有超时和输出大小上限。真实样本（黄总私宅1121.pdf，5 页）在服务器 Ghostscript 10.02.1 上验证过页数、尺寸、彩图与文字层。

识别平面图工具接收拆分文档产出的页面引用与该页的文字层（文字 + 中心百分比坐标），用 `ModelCaller.JSON` 做一次严格 JSON 识别（楼层名、主体区域、每个空间的名称/类别/位置）。M0 实证文字层是必需的：只看图会把「接待区\学习区」误读成器械健身区。模型输出经过代码后处理：排除楼梯/电梯/设备/室外，合并相邻同类的重复框，越界框丢弃；清洗结果按来源附件与页码合并进会话的 plan 分区。有明确标注的独立房间分别保留，归属不清的空间进入待确认清单。越权引用、识图失败或记账耗尽时不会写入任务进展。

确定风格工具用一次带记账的严格 JSON 模型调用，把用户指定的风格名、可选的本轮上传参考图和补充要求变成一份风格卡（配色含色值、材质、光线、家具语言、描述），写入会话任务进展的 style 分区。后续所有房间效果图共用同一份风格卡，保证风格统一。参考图只认本轮附件编号，读回时缩成预览；识图失败或预算耗尽不写状态。

彩平合成 `ComposeColorPlan` 把图像模型产出的色块层放大到线稿分辨率、用 11×11 中值滤波洗掉模型自己画的细线，再与原线稿正片叠底：墙、门窗、尺寸、房间名全部来自原图，户型不变（M0 实测「直接改图」会重画线并丢失细节，不可用）。中值滤波用 256 桶直方图，每张图每像素 O(256)，大图上不会退化成排序的平方开销。

`generate_image` 新增三个可选字段：`purpose`（color_plan/room_render/free）、`step_name`（受管设计任务填交付项编号）和 `internal_references`（拆分文档等工具产出的内部图片引用）。旧参数不含这些字段，行为逐字不变；新字段全部进入请求摘要，引用变化时不会重用到别的付费子任务。内部引用必须属于本会话，且计入参考图总数与单/多图定价档位；合计上限仍为 5 张、每轮出图仍为 3 张。彩平回写前会将颜色层与原线稿合成，房间效果图使用报价时冻结的房间位置裁切参考。跨轮继续从已登记的成果接着做。

### 首页助手的日常对话和建筑设计

任务快照和会话历史中的 `intent.plan.domain` 可取 `general` 或 `architecture`。前者处理日常内容，后者处理建筑与空间设计。规划器按本轮要交付的内容选择领域，旧记录允许缺少该字段，无需数据库迁移。领域决定专业提示和呈现方式，只有 `intent.decision` 与已启用的工具、交付范围及报价共同允许执行。

| 用户举例 | 领域 | 工作流和处理方式 |
| --- | --- | --- |
| 给这栋别墅写一条朋友圈，再改短一点 | `general` | `general` 新写和改写均返回 `answer`，不启动绘图 |
| 把上面的门店经营数据汇总成一份 PDF 周报 | `general` | `general_document` 只调用 `build_report`。普通文字报告、只列大纲或阅读 PDF 仍按文字请求处理 |
| 分析户型动线，先别画 | `architecture` | 只返回咨询文字。可按需读取 PDF 和识别平面，不能生成图片、保存章节或成册 |
| 做读书会海报 / 画别墅外观 | 分别为 `general` / `architecture` | 都可使用 `image`。普通海报不附加建筑条件，不读内部图纸、不写入方案清单 |
| 每层彩平、逐房间效果图、完整建筑方案 | `architecture` | 分别进入 `floorplan_color`、`room_render`、`design_document`。按已有报价与批次规则处理 |

一般文字轮和独立图片轮不展示其他任务的方案册。已发布文件仍可从原任务打开。切换话题后，孤立的“继续”不启动旧建筑任务。新计划遇到跨话题的“继续出图”先让用户区分具体图片和原建筑任务。回复“继续建筑出图”可明确回到原清单，仍需原报价有效且已确认。当前获准批次缺图时，即便尝试次数用完也会返回 `design_incomplete`，保留已生成结果。

### 甲第AI助手的整套出图进度

`GET /api/v1/miniprogram/agent/runs/:task_no` 可返回 `design_progress`。当轮有受管建筑出图清单时，服务端读取该轮确认的范围和跨批次成果。已归档轮次使用本轮回执，日常对话、建筑咨询、独立图片和无法确认归属的旧记录不带该字段。旧客户端仍可读取原有的 `steps`、`artifacts` 和 `documents`，无需新增数据库字段。

| 字段 | 含义 |
| --- | --- |
| `total`、`completed` | 清单图片总数和已核实成果数。PDF 单列，当前轮次结束不等于整套完成 |
| `items[]` | 每项有 `id`、`kind`（`color_plan` 或 `room_render`）、`label`、`floor`、`status`。房间另有 `room` 和同页的 `plan_id` |
| `items[].status` | `pending` 待处理，`running` 本轮正在执行，`completed` 已核实成果，`unavailable` 原成果未通过核对。报价待确认不会显示正在生成 |
| `items[].artifact` | 复用原成果预览结构，包含原轮次的 `task_no`。预览短链失效可重读快照，不会重复出图 |
| `items[].box` | 房间相对整张平面的左上角 `x`、`y` 和 `width`、`height`，均为 0 到 1 的比例。缺失时不画框 |
| `plans[plan_id]` | 可选的同页原图缩略图短链。优先使用 `id` 与 `plan_id` 相同的彩平，不能按楼层名称套用其他图纸 |

当同页尚无彩平时，服务端会在房间效果图生成后尝试单独保存一份长边不超过 512 像素的私有定位缩略图。存储目录为已有 COS 前缀下的 `agent/plan-previews/`。部署时可按原图纸的保留期限管理该目录。查询只核对所属会话、原 PDF 的可用状态及各成果的生成记录，并签发五分钟预览链接。原附件失效、缩略图生成失败或旧任务缺少缩略图时省略对应链接，仍可查看已完成的效果图。内部文件及成果原图不用于生成预览链接。

### 甲第AI助手通用 PDF 报告

在现有 `AGENT_TOOLS_ENABLED` 列表中追加 `build_report`，保留已启用的工具。服务沿用下方方案册的渲染配置、私有文件存储及已有的 `agent_documents` 表。需要模型支持 `function_call`。读入用户上传的 PDF 还要有 `pdf_input` 和 `image_input`。仅生成文字和表格报告无需拆图、报价或绘图工具。

| 报告类型 | 大纲侧重 |
| --- | --- |
| `work_report` 工作汇报 | 结果、差异、问题和下一步 |
| `market_analysis` 市场分析 | 范围、来源、比较和建议 |
| `business_plan` 商业计划书 | 需求、产品、经营方式、假设、风险和里程碑 |
| `general_report` 综合报告 | 按读者和用途组织会议纪要、活动方案等内容 |

每轮生成一份可多页的 PDF。工具接收标题、可空副标题与日期、类型及 2 至 12 节内容。第一节必须为摘要，之后至少一节正文，可穿插 2 至 8 列的表格。模型使用本轮资料和明确引用的上文拟稿。旧报告的卡片只保留标题回执，修改时若缺少正文需补传原件。报告文件不包含建筑图册页。表格和正文均受单次模型输出及工具参数大小限制。

启动时先执行公共渲染自检，再用 `--check-report-runtime` 核对报告功能。第二项自检失败时只停用通用报告。变更开关后重启服务，已运行的任务按创建时固定的工具处理。回滚前应先让在途报告完成，再撤下 `build_report` 并按版本回退。无需新增数据库字段。

后端用合法文件编号、所属账号、会话、任务和标题核对保存结果。只有成功登记后才返回完成回执。任务快照的 `documents` 只返回该轮报告，使用已有文档下载接口。报告结构有误可自动修正一次，仍然失败返回 `report_arguments_invalid`。渲染或保存失败返回 `document_unavailable`。保存应答不确定时按同一任务查回记录，避免重复发布。

### 甲第设计方案册

| 用户要交付的内容 | 任务目标 | 正式交付条件 |
| --- | --- | --- |
| 逐层彩平图片 | `floorplan_color` + `image` | 按已确认的图纸版本逐层出图 |
| 原图与渲染户型图逐层对比 | `floorplan_color` + `pdf` | 每层同时具备原平面和对应彩平。封面含可点击目录，每层单独一页，最多 60 组 |
| 建筑设计方案册 | `design_document` + `pdf` | 清单内全部图片、设计说明、设计理念、每间房的说明和材料表齐备。每个空间效果页须有同层平面，有定位数据时标出位置 |

用户指定参考图片为上传的 PDF 配色时，任务保留选定的参考图片编号，风格工具再次核对所有权及可读状态。计价按出图清单计算，原平面和房间定位图不另算绘图。一个 PDF 可以包含多层，遇到同层多版本时先确定采用哪一页。

对照册使用既有的 `build_document`，无需 `save_section`。正式成册前核对原文件、页码、交付项和图片编号，选区缺项、同图复用或原图不可读时停止交付。对照册渲染使用 `comparison=true`，校验原图与彩平一一对应、回读图像内容并检查页数。任务快照只返回该轮的对照 PDF。快照中的 `documents[].current_run` 为 `true` 时说明该文件由当前任务生成，当前版本排在首位。其余历史文档省略标记，客户端保留在历史区域。两种模式都沿用原有下载接口和权限，无需迁移数据库。服务和渲染脚本须配套升级，回退时先处理完已开始的成册任务。

在 `AGENT_TOOLS_ENABLED` 中开启 `read_document,analyze_plan,create_style,save_section,build_document`，并保留绘图能力和单价配置。拆图使用 `AGENT_PDF_GS`。每批付费范围由用户确认，仍遵守每轮最多三张图的限制。

| 配置 | 用途 |
|---|---|
| `AGENT_PROPOSAL_PYTHON` | 解释器绝对路径。需能导入 ReportLab、Pillow 和 pypdf。 |
| `AGENT_PROPOSAL_SCRIPT` | `designproposalpdf/render.py` 的绝对路径。将同目录的 `layout.py` 和 `preflight.py` 一起发布。 |
| `AGENT_PROPOSAL_PDFTOPPM` | Poppler 的 `pdftoppm` 可执行文件绝对路径。留空时从服务进程的 PATH 解析并固定，建议部署时明确配置。 |
| `AGENT_PROPOSAL_FONT_DIR` | 字体目录绝对路径。正式交付建议提供 NotoSerifSC-Regular.ttf、NotoSerifSC-SemiBold.ttf、NotoSansSC-Regular.ttf 三个静态字体。留空使用阅读器相关的 STSong-Light 回退，需在目标设备复核。 |
| `AGENT_PROPOSAL_ASSET_ROOT` | 允许服务写入的绝对目录。留空使用系统临时目录，每册独立存放。 |

本次本地验证组合为 Python 3.9、ReportLab 5.0.0、Pillow 11.3.0、pypdf 6.13.2、Poppler 26.11.0。使用以下命令可以在部署环境重放启动检查，示例假定已配置字体目录和 Poppler 路径。

```sh
"$AGENT_PROPOSAL_PYTHON" "$AGENT_PROPOSAL_SCRIPT" --check-runtime \
  --font-dir "$AGENT_PROPOSAL_FONT_DIR" --pdftoppm "$AGENT_PROPOSAL_PDFTOPPM"
# 启用 build_report 时还要检查通用报告模板
"$AGENT_PROPOSAL_PYTHON" "$AGENT_PROPOSAL_SCRIPT" --check-report-runtime \
  --font-dir "$AGENT_PROPOSAL_FONT_DIR" --pdftoppm "$AGENT_PROPOSAL_PDFTOPPM"
```

服务注册工具前会实际生成中文小样、提取文字并栅格化页面。只接受成功退出并返回 `ready` 的探测。失败时不注册 `build_document`，完整方案工作流不能据此启动付费绘图。新后端要求渲染器返回逐页检查回执，升级与回滚须以相同版本的 Go 服务和三个 Python 文件为一组。已登记的旧版本文件不会改写。

[成册大纲、质检及故障恢复](../docs/agent/方案册交付检查与恢复-20261212.md) · [设计交付与验收](../docs/agent/意图拆解与设计交付-20261212.md) · [项目接口及迁移](../docs/agent/项目搜索与跨会话偏好-20261212.md)

官方依据：[SDK v3.108.0](https://github.com/openai/openai-go/releases/tag/v3.108.0)、[文件输入](https://developers.openai.com/api/docs/guides/file-inputs)、[Function calling](https://developers.openai.com/api/docs/guides/function-calling)、[Stateless reasoning](https://developers.openai.com/api/docs/guides/reasoning)。测试使用 fake HTTP transport 与独立 MySQL 数据库，不访问真实模型或供应商密钥。

### 助手与主线绘图的兼容约定

- 普通绘图默认使用生产的固定模型。仅普通绘图可由服务端显式启用已配置的备用线路，助手任务始终按冻结请求的规格单发。所有新任务先确认报价，8.0.125 可在原任务使用文字确认单。历史任务按已存回执恢复。见[价格确认与旧版兼容](../docs/agent/image-confirmation-20261217.md)。
- 用户灵石按确认的报价结算。后台模型成本为估算值，出图回执表 `ai_image_attempts` 由原有任务表初始化程序创建。旧客户端新发的绘图需求也必须确认。已入队的历史任务沿用冻结的数据。
- 接入顺序、可选开关与回退见 [8.0.134 主线合入清单](../docs/miniprogram-8.0.134-main.md)。

## 项目结构

```
service/
├── config/          # 配置模块
│   └── config.go   # 应用配置（MySQL、Redis、微信、服务器）
├── model/           # 数据模型
│   └── user.go     # 用户模型和数据访问层
├── component/       # 组件（数据库、Session等）
│   ├── database.go # MySQL连接初始化
│   └── session.go  # Redis Session存储初始化
├── function/        # 功能函数
│   ├── password.go # 密码加密/验证
│   └── wechat.go   # 微信API调用
├── processor/       # 处理器（策略模式）
│   ├── auth_strategy.go    # 登录策略接口
│   ├── wechat_auth.go      # 微信code登录策略
│   └── password_auth.go    # 账号密码登录策略
├── route/           # 路由
│   ├── middleware.go       # 中间件（认证、Session管理）
│   ├── miniprogram.go      # 小程序路由
│   └── management.go       # 管理后台路由
└── main.go          # 入口文件
```

## 功能特性

### 1. 策略模式实现登录
- **微信code登录** (`WechatAuthStrategy`)
- **账号密码登录** (`PasswordAuthStrategy`)
- 易于扩展新的登录方式

当前补充说明：

- 小程序微信登录现在会先通过微信 `code2session` 获取真实 `openid/unionid` 再识别用户，保证同一个微信号在不同设备上仍归属于同一个账号
- 小程序当前已支持同账号多设备登录，不再因为设备不一致而拦截登录
- 小程序 `POST /api/v1/miniprogram/login/password` 仍可携带 `device_id`，但不再把它作为设备绑定校验前提
- 旧的设备换绑接口已下线，后端不再提供单独的“换绑设备”能力
- 管理后台登录仍保持原样，不要求 `device_id`

### 2. API路由
- **小程序API**: `/api/v1/miniprogram/*`
  - `POST /api/v1/miniprogram/login` - 微信code登录
  - `POST /api/v1/miniprogram/login/password` - 小程序账号密码登录（`device_id` 可选）
  - `GET /api/v1/miniprogram/me` - 获取当前用户
  - `POST /api/v1/miniprogram/logout` - 登出
  - `GET /api/v1/miniprogram/templates/favorites` - 获取当前登录用户的收藏模板列表
  - `POST /api/v1/miniprogram/user/orders/:id/cancel` - 取消订单（当前仅支持待支付充值单）

当前 AI 视频补充说明：

- 设计师工作台的独立新版使用 `/api/v1/miniprogram/ai-video-studio/*`，管理接口为 `/api/v1/management/ai-video-studio/*`，与下述旧版接口分开。
- 新版全局并发默认 **3**，由管理台 `limits.max_concurrency` 覆盖；已有显式配置不会自动改写。不确定提交继续占用并发，需核对后处理。
- 新版报价和首次批次创建都核对模式、有效价格与媒体依赖；幂等重放、历史查询保持可用。参考素材单类上限显式为 `0` 时禁用该类。
- 管理配置响应新增只读就绪状态：`billing_ready`、`media_storage_ready`、`media_signing_ready`、`ffprobe_ready`、`new_tasks_ready`、`disabled_reason` 和逐模式 `mode_readiness`；保存配置不得回写这些字段。
- 新版素材留存上限为 50MB，超限返回 HTTP 413 和明确原因；临时直链不等于稳定留存。详细接口与本次修复见 [AI 视频修复记录](../docs/phase3/ai-video-fixes-20261117/README.md)。

- `POST /api/v1/miniprogram/ai/video/create` 当前已按老张视频接口实现
- 支持纯文生视频、单图动画视频、首尾帧动画视频
- 首尾帧模式下，后端会把前端传入的 `start_frame_url`、`end_frame_url` 或上传文件转换成老张接口要求的两个 `input_reference`
- 横屏默认模型为 `veo-3.1-landscape-fast-fl`
- 竖屏默认模型为 `veo-3.1-fast-fl`
- 当前视频结果仍由后端统一下载、加水印并上传到自家 COS 后再返回给前端

- **管理后台API**: `/api/v1/management/*`
  - `POST /api/v1/management/login` - 账号密码登录
  - `GET /api/v1/management/me` - 获取当前用户
  - `POST /api/v1/management/logout` - 登出
  - `GET /api/v1/management/dashboard/overview` - 后台总控台总览接口，返回今日新增用户、订单、任务、认证与异常摘要
  - `GET /api/v1/management/dashboard/trends` - 后台总控台最近 7 天趋势接口
  - `GET /api/v1/management/dashboard/todos` - 后台总控台待办与异常队列接口
  - `GET /api/v1/management/designers` - 后台设计师中心列表接口，支持按关键词、认证状态、主页公开状态筛选
  - `GET /api/v1/management/designers/:id` - 后台设计师中心详情接口，返回资料、认证、作品、评价与统计摘要
  - `PATCH /api/v1/management/designers/:id/visibility` - 后台切换设计师主页公开状态
  - `PATCH /api/v1/management/designers/:id/service-status` - 后台切换设计师接单开关
  - `GET /api/v1/management/membership-operations/overview` - 后台用户会员运营总览接口，返回会员用户、快到期、已过期和权限异常数量
  - `GET /api/v1/management/membership-operations/users` - 后台用户会员运营列表接口，支持按关键词、会员状态、下载权限筛选
  - `GET /api/v1/management/distribution/overview` - 后台分销邀请中心总览接口，返回邀请人数、邀请注册数、邀请付费数和奖励汇总
  - `GET /api/v1/management/distribution/inviters` - 后台分销邀请中心邀请人排行接口，支持按用户名、昵称、邀请码筛选
  - `GET /api/v1/management/distribution/rewards` - 后台分销邀请中心奖励明细接口，支持按用户名、昵称和奖励描述筛选
  - `GET /api/v1/management/content-analytics/overview` - 后台内容运营分析总览接口，返回模板总量、下载、解锁、互动和精选案例组数量
  - `GET /api/v1/management/content-analytics/download-ranking` - 后台内容运营分析模板下载排行接口
  - `GET /api/v1/management/content-analytics/engagement-ranking` - 后台内容运营分析互动排行接口
  - `GET /api/v1/management/content-analytics/new-templates` - 后台内容运营分析新上架模板表现接口
  - `GET /api/v1/management/content-analytics/low-conversion` - 后台内容运营分析低转化模板识别接口
  - `GET /api/v1/management/content-analytics/featured-cases` - 后台内容运营分析精选案例观察接口
  - `GET /api/v1/management/risk-control/overview` - 后台风控台总览接口，返回同设备账号、设备换绑、支付异常和任务失败概览
  - `GET /api/v1/management/risk-control/device-groups` - 后台风控台多账号同设备识别接口
  - `GET /api/v1/management/risk-control/device-changes` - 后台风控台近期换绑设备提醒接口
  - `GET /api/v1/management/risk-control/alerts` - 后台风控台异常支付 / 异常任务告警接口
  - `GET /api/v1/management/risk-control/users` - 后台风控台用户风险标签接口
  - `GET /api/v1/management/support-tickets/overview` - 后台售后 / 异常工单中心总览接口
  - `GET /api/v1/management/support-tickets` - 后台售后 / 异常工单中心列表接口
  - `GET /api/v1/management/support-tickets/:id` - 后台售后 / 异常工单中心详情接口
  - `POST /api/v1/management/support-tickets` - 后台人工创建投诉工单接口
  - `POST /api/v1/management/support-tickets/:id/assign` - 后台工单分配给当前管理员接口
  - `POST /api/v1/management/support-tickets/:id/status` - 后台工单状态更新接口
  - `POST /api/v1/management/support-tickets/sync-system-exceptions` - 后台一键同步异常订单 / 失败任务为系统工单接口
  - `GET /api/v1/management/report-center/overview` - 后台报表导出中心概览接口
  - `GET /api/v1/management/report-center/reports` - 后台报表导出中心报表预览接口
  - `GET /api/v1/management/report-center/export` - 后台报表导出中心 CSV 导出接口
  - `GET /api/v1/management/orders` - 后台订单中心列表接口，查看充值单、认证费和业务消费单
  - `GET /api/v1/management/ai/tasks` - 后台 AI 图片任务中心列表接口
  - `GET /api/v1/management/ai/tasks/:id` - 后台 AI 图片任务详情接口，返回请求载荷、结果载荷与错误信息
  - `GET /api/v1/management/ai/video-tasks` - 后台 AI 视频任务中心列表接口
  - `GET /api/v1/management/ai/video-tasks/:id` - 后台 AI 视频任务详情接口，返回提示词、外部任务ID、结果地址和错误信息
  - `GET /api/v1/management/users/:id/workbench` - 后台用户360聚合接口，返回会员信息、最近订单、最近任务、灵石摘要、最近流水与设备风险信息

当前后台补充说明：

- 后台前端目录为 `background/`，采用 React + Vite
- 当前已完成并接入真实数据的后台页面包括：
  - `总控台 /dashboard`
  - `设计师中心 /designer-center`
  - `分销 / 邀请中心 /distribution`
  - `内容运营分析 /content-analytics`
  - `风控台 /risk-control`
  - `售后 / 异常工单中心 /support-tickets`
  - `报表导出中心 /report-center`
  - `用户会员运营 /membership-operations`
  - `订单中心 /recharge`
  - `AI任务中心 /ai-tasks`
  - `用户360工作台 /user-workbench`
- 其中 `总控台` 当前会优先调用 `/api/v1/management/dashboard/overview`、`/trends`、`/todos` 三个聚合接口展示真实经营数据与待办入口
- 其中 `设计师中心` 当前会优先调用 `/api/v1/management/designers`、`/:id`、`/:id/visibility`、`/:id/service-status` 做设计师列表、详情、主页公开状态和接单开关管理
- 其中 `分销 / 邀请中心` 当前会优先调用 `/api/v1/management/distribution/overview`、`/inviters`、`/rewards` 做邀请关系总览、邀请人排行和奖励发放排查
- 其中 `内容运营分析` 当前会优先调用 `/api/v1/management/content-analytics/overview`、`/download-ranking`、`/engagement-ranking`、`/new-templates`、`/low-conversion`、`/featured-cases` 做内容表现和转化观察
- 其中 `风控台` 当前会优先调用 `/api/v1/management/risk-control/overview`、`/device-groups`、`/device-changes`、`/alerts`、`/users` 做设备风险识别、异常告警和风险用户汇总
- 其中 `售后 / 异常工单中心` 当前会优先调用 `/api/v1/management/support-tickets/overview`、`/support-tickets`、`/:id`、`/:id/assign`、`/:id/status`、`/sync-system-exceptions` 做工单收口、分配和关闭
- 其中 `报表导出中心` 当前会优先调用 `/api/v1/management/report-center/overview`、`/reports`、`/export` 做报表预览与 CSV 导出
- 其中 `用户会员运营` 当前会优先调用 `/api/v1/management/membership-operations/overview`、`/users` 做会员用户总览、快到期/已过期筛选和来源订单排查
- 历史模板下载按[冻结和切换步骤](docs/LEGACY_DOWNLOAD_ENTITLEMENTS.md)准备表与水位。全部写入入口接管并核实在途订单后再单独冻结。受管会员到期、停用或退款不会回退到任意充值记录。
- 其中 `AI任务中心` 当前会优先调用 `/api/v1/management/ai/tasks`、`/ai/tasks/:id`、`/ai/video-tasks`、`/ai/video-tasks/:id` 做任务列表、详情和异常排查
- 其中 `用户360工作台` 当前会优先调用 `/api/v1/management/users/:id/workbench` 做单用户聚合展示，避免前端分别拼多段接口；本轮已补充设备风险信息、同设备账号识别和风险标签返回

### 3. Session管理
- 使用Redis存储Session
- Cookie名: `sessionid`
- 不使用JWT，纯SessionID方案

## 环境变量配置

```bash
# MySQL配置
MYSQL_DSN=root:password@tcp(127.0.0.1:3306)/jiadilinguang?charset=utf8mb4&parseTime=True&loc=Local

# Redis配置
REDIS_ADDR=127.0.0.1:6379
REDIS_PASSWORD=

# 微信配置
WECHAT_APPID=your_appid
WECHAT_APPSECRET=your_appsecret

# 小程序虚拟支付
# VIRTUAL_PAY_ADMIN_REFUND_ENABLED 管理端主动退款开关，默认关闭：发起退款会预扣灵石并向微信真实退款，
# 需先在沙箱走通一笔完整退款再设为 true。关闭不影响微信侧发起的退款回执的收尾。

# 企业客服配置
ENTERPRISE_WECHAT_SERVICE_PHONE=13959877676
ENTERPRISE_WECHAT_CUSTOMER_SERVICE_CORP_ID=ww673b3a4edf114110
ENTERPRISE_WECHAT_CUSTOMER_SERVICE_URL=https://work.weixin.qq.com/kfid/kfccb23bfff32bc9c6f
# ENTERPRISE_WECHAT_DOWNLOAD_4K_QRCODE_URL 继续沿用线上现有二维码配置
# ENTERPRISE_WECHAT_DOWNLOAD_4K_TIP=完成手机号授权验证后，可下载保存高清原图。

# 服务器配置
HTTP_ADDR=:8080
SESSION_SECRET=REPLACE_WITH_LOCAL_SESSION_SECRET

# AI 生图配置
LAOZHANG_API_KEY=your_laozhang_api_key
LAOZHANG_IMAGE_BASE_URL=https://api2.laozhang.ai
# 生图按分辨率固定选模，以下值供生产配置核对与真实测试检查使用
LAOZHANG_IMAGE_MODEL=gpt-image-2.5-web

# AI 视频配置（与生图网关独立）
AI_VIDEO_API_BASE_URL=https://api.laozhang.ai
AI_VIDEO_MODEL=veo-3.1-landscape-fast-fl
```

### 生图模型与派发保护

启用新版本前请先核对旧库是否已有批次列，见[单次请求覆盖多张图的记账、迁移与回退](docs/IMAGE_BATCH_RECEIPTS.md)。历史缺少批次证据的记录保持待核。

在生产服务的 `service/bin/.env` 维护一份 `LAOZHANG_API_KEY`，启动时通过 `export AGENT_PROVIDER_KEY_LAOZHANG="$LAOZHANG_API_KEY"` 供智能体使用。智能体保存 `env:AGENT_PROVIDER_KEY_LAOZHANG` 引用，生图和聊天配置的 `api_key` 留空。修改后重新加载环境并重启 API。仅向老张官方 HTTPS 网关派发。

默认 `LAOZHANG_IMAGE_ROUTE_POLICY=fixed`。未配置、值不支持或带额外空格时均保持固定策略。普通生图和甲第 AI 助手使用下表。

| 分辨率 | 生图模型 | 参考图传输 |
| --- | --- | --- |
| 1K、2K、未指定 | `gpt-image-2.5-web` | 编辑接口按顺序上传图片文件 |
| 4K | `gemini-nano-banana-3` | Gemini 原生接口内嵌图片，指定 4K |

固定策略下不读取旧比例、次模型和手工备用配置。已有 `gpt-image-2-vip` 行按兼容编号读取，不重复启用。仅服务端明确填写 `LAOZHANG_IMAGE_ROUTE_POLICY=configured` 时，普通生图才可使用主线的模型配置与备用链，可能新增供应商请求。助手仍按规格单发。任务详情记录实际使用的模型和协议，历史账单保持原值。

Nano Banana 的 4K 原始回图须满足长边至少 3840 像素且总像素至少 8294400，调整画布前检查。像素达标不能代替画质验收。智能体工具参数不能指定供应商，私有参考图按文件或内嵌字节上传。新闽南 RunningHub 与 ToAPIs 继续使用各自接口，不跨供应商补发。

- 派发前写入 `ai_image_attempts`。只有明确的容量拒绝才允许按已配置的普通生图链路切换该图。空响应、受理不明、断线、超时、回执写入失败或存储结果不明时保留待核，不重发已成功的图，不整单重试。仅在确认未交付且结算证据充分后退还相应灵石。
- 常规请求上限 300 秒，4K 或多参考图上限 540 秒，总任务上限 600 秒。剩余时间不足 330 秒时不再派发，留出保存时间。上游可能已对断线或无图响应收费，参见[老张计费与失败说明](https://docs.laozhang.ai/api-capabilities/image-billing-and-failures)。
- `GET /api/v1/management/ai/overview` 返回 `image_routes` 和 `image_spend_7d`。仅当该窗口已全部对账且存在交付时，才显示每张交付实扣。内部估值、上游实扣与灵石退款分别统计。
- `GET /api/v1/management/ai/tasks/:id` 增加 `image_attempts` 和 `image_retry_blocked`。有交付、实扣或费用未明的记录时，`POST /api/v1/management/ai/tasks/:id/retry` 拒绝整单补偿。明确未扣费的失败单可补偿一次。智能体子任务须回所属会话处理。没有记录的历史任务先人工核账。

**离线对账**　用独立只读权限导出并核实老张账单，转换为表头为 `request_id,model,usd_micros` 的 CSV，0.03 美元填写 `30000`。在 `service` 目录使用已配置的 `MYSQL_DSN` 运行 `go run ./cmd/image_reconcile -apply < verified.csv`。工具逐行写入，只接受上游请求 ID 和模型完全匹配的已结束请求。重复导入相同金额无副作用。遇到错误停止，之前成功的记录保留。未取得请求 ID 的记录留待人工核查，禁止按时间猜配。此工具不拉取账单，不操作用户钱包。

**上线与回退**　先核查两档模型和参考图传输。经授权可用 `live_smoke` 构建的 `TestLiveImageSmoke` 做付费验证。设置 `JDLG_LIVE_IMAGE_SMOKE=1` 和 `JDLG_DRAW_SMOKE_TIER=2K` 或 `4K`，每次执行仅生成一张合成参考图的结果并回读原图和预览。回退前需注意旧版本可能恢复 VIP 和 2.6，先核对当时的模型及分流配置，保留逐张记录，禁止重放已提交的任务。

### 参考图和输出画布

图生图的「跟随原图」请求使用 `canvas: "source"`。普通 `/ai/draw` 将 `original_image_url`、`source_width`、`source_height` 放在 `payload` 内。综合设计、亲子设计、乡村别墅和建筑换新使用顶层 `canvas` 与尺寸字段，后端从原有图片字段选出主图。首张用户上传的参考图可作为海报、文创和亲子模式的主图。宽高为主图按正确方向显示的整数像素尺寸。通用手动比例继续使用 `16:9`、`1:1`、`9:16`。

新闽派图生图沿用相同的自动比例字段，手动时使用 `canvas: "manual"` 和整数 `width`、`height`。它的 RunningHub 图生图工作流在生成后校正输出画布，文生图仍通过工作流的尺寸节点接收宽高。

服务端优先请求合法的同比例尺寸。上游只能接近目标比例时，结果在存储前等比缩放并居中补白，原图下载和水印预览都使用修正后的画布。超高清档放不下同比例尺寸时按比例缩短长边，不压缩短边，避免成图被大面积补白。来源尺寸单边上限为 16384 像素。约分后的最小同比例画布超过 16777216 像素时（像素多且宽高没有公约数的大图，例如 7777×6008），逐级缩小取偏差 0.5% 以内的近似比例，接口不再要求手动选择比例。上游成图另按 33554432 像素（8192×4096）设上限，只拦截失控的图：gemini 的 4K 成图约 1690 万像素，高于画布上限，不能沿用画布上限校验。

流式聊天的老张默认接口为 `https://api2.laozhang.ai/v1/chat/completions`（[官方备用域名公告](https://www.laozhang.ai/zh-cn)），模型仍为 `gpt-5.5`。`ai_api_config` 中启用的 `ai_chat` 配置可覆盖接口和密钥。付费任务以当前数据库的启用状态为准。无任何配置记录才沿用内置默认，全部停用或读取失败时不发单。旧缓存不能授予调度权限。供应商决定模型及环境密钥，接口路径决定 Completions 或 Responses 协议；二者独立，不能根据 Completions 路径推断为老张。显式供应商与已知接口主机冲突时会拒绝请求。未配置老张密钥时继续沿用方舟默认；后台明确配置的原域名不会被强制替换。

## 数据库表结构

### users 表
```sql
CREATE TABLE IF NOT EXISTS users (
    id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    username VARCHAR(64) NOT NULL,
    password VARCHAR(255) DEFAULT NULL,
    openid VARCHAR(128) DEFAULT NULL,
    unionid VARCHAR(128) DEFAULT NULL,
    user_type VARCHAR(32) NOT NULL DEFAULT 'miniprogram',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uk_username_type (username, user_type),
    UNIQUE KEY uk_openid (openid),
    INDEX idx_user_type (user_type)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
```

## 使用示例

### 1. 微信小程序登录
```bash
curl -X POST http://localhost:8080/api/v1/miniprogram/login \
  -H "Content-Type: application/json" \
  -d '{"code": "wx_code_from_miniprogram", "device_id": "device_fingerprint_xxx"}'
```

### 2. 管理后台登录
```bash
curl -X POST http://localhost:8080/api/v1/management/login \
  -H "Content-Type: application/json" \
  -d '{"username": "admin", "password": "password123"}'
```

### 3. 获取当前用户（需要登录）
```bash
curl -X GET http://localhost:8080/api/v1/miniprogram/me \
  -H "Cookie: sessionid=your_session_id"
```

### 4. 小程序账号密码登录（可选携带 device_id）
```bash
curl -X POST http://localhost:8080/api/v1/miniprogram/login/password \
  -H "Content-Type: application/json" \
  -d '{"username": "test_user", "password": "123456", "device_id": "device_fingerprint_xxx"}'
```

### 5. 取消订单
```bash
curl -X POST http://localhost:8080/api/v1/miniprogram/user/orders/123/cancel \
  -H "token: your_token"
```

## 日志

- 后端启动后会在当前运行目录自动创建 `APPlog/` 目录
- 日志文件按自然日拆分，例如：
  - `APPlog/2026-04-03.log`
  - `APPlog/2026-04-04.log`
- 当前接入的日志范围包括：
  - 标准 `log.Printf / log.Println`
  - Gin 访问日志
  - Gin 错误日志
- 如果线上仍通过 `nohup` 启动，建议把标准输出重定向到 `nohup.out`，不要再把主业务日志继续堆到单个 `app.log`
- 如果已经存在历史大文件 `app.log`，可以使用下面这个拆分工具按日期拆分：
  - 代码位置：`service/cmd/split_applog/main.go`
  - 示例命令：`go run ./cmd/split_applog -input app.log -output APPlog`

## 运行

```bash
# 编译
go build -o service.exe .

# 运行
./service.exe
```

## 一次性数据迁移

后端二进制内置了 `service/sql/*.sql` 下的迁移文件，可在部署时单独执行一次：

```bash
./service.exe migrate --list
./service.exe migrate clear_masterplan_coloring_sections.sql
```

- 迁移记录会写入数据库表 `app_data_migrations`
- 普通数据迁移按文件名登记。模板排序和逐页方案册由结构迁移器核对现场状态。表结构变更不能依赖事务回滚，执行前要备份，并按[模板索引顺序](../docs/模板公开排序与计数迁移-20261228.md)演练正向与逆向操作。
- 适合这种“上线时顺手清理一批线上配置数据”的场景

## 扩展新的登录策略

1. 实现 `AuthStrategy` 接口：
```go
type MyAuthStrategy struct {
    // ...
}

func (s *MyAuthStrategy) GetStrategyName() string {
    return "my_auth"
}

func (s *MyAuthStrategy) Login(ctx context.Context, req interface{}) (*AuthResult, error) {
    // 实现登录逻辑
}
```

2. 在 `main.go` 中注册：
```go
myStrategy := processor.NewMyAuthStrategy(...)
authProcessor.RegisterStrategy(myStrategy)
```

3. 在路由中使用：
```go
strategy, _ := authProcessor.GetStrategy("my_auth")
result, err := strategy.Login(ctx, req)
```

## 三期内容、分享和通知

首批实现的接口、默认关闭开关、迁移/回退及未完成项见[三期接入说明](../docs/phase3/README.md)。本地构建不代表生产部署或服务号真实验收。

### 笔记评论与回复

公开版本和团队笔记均沿用各自的 `/interactions` 路径。支持回复的阅读器在首次获取、翻页和刷新时都传入 `GET /interactions?comment_threads=1`。未传、重复或值不是 `1` 时，返回 `comment_threads: false`，只在未删除的一级评论中计数、分页和生成游标。即使原评论被删除，其回复也不会提升为旧版一级评论。两个视图共用同一笔记版本的点赞和收藏数据。

GET 返回 `comment_threads: true` 时，`comments` 中的每条记录包含 `parent_id`、`is_author`、`liked` 和 `like_count`。一级评论按时间倒序，回复按正序紧随，`limit` 仍限制总条数，跨页按 `parent_id` 归组。作者标识只认服务端保存的原作者。旧服务未声明该能力时，客户端继续使用普通评论。

评论读取沿用正文权限。平台公开笔记保持可匿名读取，工作台受保护笔记需验证登录状态、有效账号及完整头像昵称，团队笔记继续按团队共享授权读取。

`POST /comments` 可在 `text` 之外传入 `parent_id` 指定回复目标。楼内回复归入同一条一级评论，一级评论删除后保留其他人的发言。`POST /comments/:comment_id/like` 必须传布尔字段 `active`，返回 `active` 和 `count`。写操作沿用现有身份与版本校验，回复沿用评论审核，数据复用现有跟踪记录表，无需迁移。评论和回复提交的请求超时为 30 秒，包含最长 20 秒的文本审核。其他互动操作维持 8 秒超时。

## 三期内容链接导入

导入默认关闭，运行变量、独立迁移、平台适配范围及恢复规则见 [导入方案](../docs/phase3/content-import-plan-20261027.md)。主服务只使用服务端供应商配置和受保护的Cookie文件；公众号视频浏览器采集为独立进程，部署门禁见 [Capture Worker](contentcapture/README.md)。不要把配置已填、单元测试或临时媒体地址当作已导入/已发布/生产验收完成。

`DELETE /api/v1/miniprogram/workbench/imports/:id` 按当前登录账号和获准管理的归属删除最近导入记录，重复请求可返回 `200` 和 `{"deleted":true}`。删除后详情和重试接口返回 `404`，原幂等键仍保留。导入任务继续按原状态处理，生成的草稿和素材仍可在内容创作中访问。部署前先执行 [导入历史迁移](sql/phase3_content_import_history_up.sql)，应用回退时保留该可空列及隐藏记录。

### 公众号文章导入服务

线上 Go 服务读取 `/www/wwwroot/jiadilingguang/api/.env.local`。在该文件原有条目中填写下列变量，保留 root 所有权和 0600 权限。进程环境中的同名变量优先。部署含该适配器的后端后，重启 Go 服务使配置生效。

```dotenv
DAJIALA_API_KEY=
DAJIALA_VERIFYCODE=
```

- `DAJIALA_API_KEY` 非空时，公众号文章改用极致了的 [文章详情接口](https://s.apifox.cn/410674f9-f451-4b4f-957a-5f54f243bc83/402258301e0)。账户已设置 API 附加码时填写 `DAJIALA_VERIFYCODE`。真实密钥和附加码放在服务器私有配置中。
- 文章详情按每篇调用一次。公众号原生视频按正文中的 `wxv` 标识回填。正文中的视频号卡片通过 [作品 ID 转换](https://s.apifox.cn/410674f9-f451-4b4f-957a-5f54f243bc83/api-302964463) 和 [视频号下载 V2](https://s.apifox.cn/410674f9-f451-4b4f-957a-5f54f243bc83/472855154e0) 解析。遇到下载响应中的不同会话标识时，再转换一次并确认作品 ID 一致。每个不同卡片会额外产生两次或三次接口调用，按账户实际计费。视频只接受校验过的腾讯 HTTPS 媒体地址。
- 正文背景图走私有图片转存，并在授权后按原位置生成背景样式。小程序请求带 `X-JDLG-Article-Layout: backgrounds-v1` 时读取完整排版。旧版小程序在同一区块内用普通图片显示背景图，保留图文顺序和视频位置。旧版保存标题或封面时，服务端保留存档中的完整正文和背景样式。
- 工作台可通过 `POST /api/v1/miniprogram/workbench/media/:id/playback` 为获准访问的 MP4 申请 10 分钟的播放票据。票据地址支持 Range 及跳转进度。每次读取重新核对账号、工作台授权和素材归属。
- 清空或移除 Go 服务中的 `DAJIALA_API_KEY` 并重启即可恢复直接读取公众号原文和独立视频采集流程。导入成功需以真实草稿正文、图片顺序和视频位置与原文对照为准。

三期媒体可通过 `CONTENT_MEDIA_STORAGE=cos` 选用私有COS，Bucket/Region默认复用既有服务端COS配置，或用 `CONTENT_MEDIA_COS_BUCKET`、`CONTENT_MEDIA_COS_REGION` 显式指定；`CONTENT_MEDIA_COS_PREFIX` 默认 jd-content-private。图片/视频先校验并以私有ACL保存，再验证匿名读取被拒绝；客户端继续走原授权媒体接口，不得到COS公开直链。文件系统模式继续使用原本地文件；COS模式只读取私有COS，切换前应完成既有素材受检转存。支持JPEG、PNG、GIF、WebP和MP4；Range读取采用有界流，并发与来源限速独立于浏览事件写入。

工作台文档使用腾讯云数据万象把 PDF、DOCX、PPTX 按需转成 JPEG。部署前须在对应 COS 桶开通计费的文档处理能力，服务端身份须能读原件、写私有缓存。采用 `CONTENT_MEDIA_STORAGE=cos` 时，原件继续保存在 `CONTENT_MEDIA_COS_PREFIX`，首次授权预览会把原件暂存到同一桶的 `${CONTENT_MEDIA_COS_PREFIX}/document-preview` 私有子目录；数据万象只需读取该子目录。原件在本地文件系统时，可显式设置 `CONTENT_DOCUMENT_PREVIEW_STAGE_LOCAL=true` 并配置同一组服务端 COS 参数，使用相同的暂存目录。该选项默认为 false。若要限制历史暂存及预览图保留时间，可为该子目录设置存储桶生命周期；过期后按需重建。配置完成前，用户仍可在预览失败提示下查看原文件。[接口及权限](../docs/api/workbench-document-preview.md)
# 内容创作呈现契约

`article_v2` 正文继续使用 `schema: 1`、有序 `blocks`，支持可选字段 `presentation: article | gallery | video`。
图集包含连续图片和独立正文，视频包含单个主视频和独立正文；复杂混排、公众号 `layout_html` 保留文章形态。
保存与查询响应中的 `presentation` 由服务端按正文推导，不接受额外客户端归属或权限字段。
工作台上下文返回 `presentation_formats`；小程序仅在后端声明支持时保存该可选字段，旧服务端继续接收原有正文格式。
`type=gallery` 可筛选图集，`type=article` 筛选文章，旧中文 `type=图文` 仍包含两者。无数据库迁移。
导入网关作品的整条文案存入独立正文段落，媒体 `caption` 只承载单个媒体的短说明。

图文图片继续通过 `POST /api/v1/miniprogram/workbench/media` 的 multipart `file` 上传原文件；图片请求可在同一 multipart 表单附带可选 `cover_base64`，值为客户端压缩图片的纯 base64（不带 data URL，解码后最多 256 KiB、最多 100 万像素）。服务端验证其确为图片并统一生成 480×480 JPEG74 缩略图；缺少或不合格的可选缩略图会被忽略，原图仍正常保存并在首次读取缩略图时生成缓存，兼容旧客户端。响应中的 `media_id` 同时用于两条鉴权读取路径：`GET /api/v1/miniprogram/workbench/media/:id` 返回保存时的原图，`GET /api/v1/miniprogram/workbench/media/:id/cover` 返回压缩缩略图。编辑器和列表默认显示缩略图，用户明确查看时再读取原图；客户端压缩失败不得用压缩结果覆盖原图上传。两条读取路径都沿用当前工作台账号和归属权限，不暴露对象存储地址。

### 视频工作区与可恢复上传

视频编辑沿用 article_v2，新增可选 `video_layout`（`channels`/`douyin`）、`share_copy`、`moments_copy`（分别最多2000字）和 `draft_only`。`draft_only:true` 仅允许私有视频草稿，可以暂缺标题/主视频；授权归属与素材校验不放宽，预览和发布均拒绝未完成草稿。历史版本默认视频号式阅读且不原地改写。客户端必须读取 workbench context 的 `video_editor_fields` / `video_resumable_upload` 能力；不支持时明确提示升级，避免静默丢失新字段或回退到旧50MiB上传路径。

新增 workbench 接口（沿用登录、资料及管理权限门禁）：

- `POST /media-uploads`：`{owner_id,rights,filename,size,fingerprint,reset?}`，fingerprint为原文件SHA-1；按租户/操作者/归属/权属/指纹/大小恢复同一会话。只有状态明确返回 `reset_required:true` 时才发送 `reset:true`，已完成素材永不重置。
- `GET /media-uploads/:id`：查询状态并可恢复后台完成任务。
- `POST /media-uploads/:id/parts/:part`：multipart `file`，分片编号从0开始，4MiB传输单元；只约束单次请求，不限制作品总大小或时长。 小程序使用 `wx.request` 直接发送内存中的 multipart 二进制分片，服务端签名和分片协议兼容已有客户端。
- `POST /media-uploads/:id/complete`：分片齐全后返回 `processing:true`，后台流式合并、校验、存储与入库；轮询状态直到 `asset` 或可重试 `error`。重复完成返回同一素材。

状态为 `{upload_id,chunk_size,uploaded_parts,processing,error?,retryable,reset_required,asset?}`。`retryable:true` 只重试 complete，不重传已成功分片；`reset_required:true` 清除客户端会话并用同一原文件发起 `reset:true` 的 begin。客户端保存不含登录令牌的会话标识，重新选择同一原文件后可续传；切换账号/草稿停止回填与后续传输。分片用SHA-256校验，整文件核对声明的SHA-1，入库日志继续使用SHA-256。

配置：文件系统模式要求 `TRACKING_MEDIA_DIR` 是绝对私有目录；可通过 `CONTENT_VIDEO_UPLOAD_DIR` 指定独立绝对暂存目录。COS模式除现有私有Bucket配置外，也必须提供本地私有暂存目录。未完成会话保留7天，完成会话保留30天；扫描清理每小时最多一次，进行中的处理不会被清理，已清理的完成会话会从已登记素材恢复幂等结果。合并期间暂存分片、合并文件与最终对象需要额外磁盘空间，应监控容量。反向代理需允许一个4MiB分片加multipart开销（至少5MiB）；保留请求级超时及防护，不再用旧单文件50MiB阈值判断视频作品。COS每个对象分片写入依分片大小设置独立技术超时，卡住时取消当前请求并Abort未完成multipart，不对整个视频作品设总超时。播放采用已授权Range流式读取，COS响应头和上下游连续30秒无数据会超时，但持续传输不会受到30秒总时长限制。

当前播放格式仍为标准MP4，MOV会明确提示转换为MP4；此次未新增转码服务。没有业务时长与总大小上限，不代表设备、本地磁盘或存储服务拥有无限物理容量。真实COS大文件及微信iOS/Android录制/相册文件仍需部署后的联调验收。

### 视频笔记选帧封面

`GET /api/v1/miniprogram/workbench/context` 的 `video_cover_frames` 表示选帧可用。默认关闭。设置 `CONTENT_VIDEO_COVER_FRAMES_ENABLED=true` 后，服务端优先使用私有 COS 数据万象读取元信息和截帧。使用数据万象须绑定存储桶并为服务端授予 `cos:GetObject`、`ci:GenerateSnapshot`，相关操作由数据万象计费。数据万象无法提供可用画面时，服务端可用 `ffprobe` 和 `ffmpeg` 从经授权的私有 COS 对象生成 JPEG。 [获取媒体信息](https://cloud.tencent.com/document/product/436/115303) · [同步截帧](https://cloud.tencent.com/document/product/436/121040)

启用同一配置后，只有一个 MP4 且尚无独立封面图的已发布内容也能使用服务端分享封面。好友与朋友圈的衍生图按发布版本共用一张视频帧，保存在现有私有封面缓存中。每个后端进程同时只为一个冷缓存版本取帧，繁忙时立即返回 429。 [分享封面接口](../docs/api/public-reading-access.md)

`POST /api/v1/miniprogram/workbench/media/:id/video-cover-frames` 验证工作台写权限和同归属的 MP4 素材。请求体包含必填的 `owner_id` 和可选的整型 `time_ms`，时间从 0 开始且须小于视频时长。返回的 `data` 为 `{duration_ms, frames:[{time_ms,jpeg_base64,recommended}]}`。省略时间时从视频内取五个候选时间点。数据万象未能截取的画面尝试由本地解码补齐，其中一帧标记为推荐。候选仍少于五张时，已取得的 3–4 张继续可用。少于三张时保留时长并返回空数组，可重试或手动指定时间。指定时间成功时返回单张 JPEG。响应不缓存，单张最大 768 KiB，云端操作与本地回退共用 15 秒超时，数据万象最多占用其中 5 秒。单实例同时处理最多 4 批，单账号每分钟最多 20 次请求。本地只处理最大 500 MiB、宽和高各不超过 4096 像素的 MP4，在私有临时文件中逐帧处理并在结束后清理。用户选择候选帧或确认手动截取帧后可立即预览。保存时小程序使用现有媒体上传与草稿保存接口完成封面更新。


### 固定版本内容海报

`GET /workbench/content-poster?content_id=...&content_version=...` 必须带明确的已发布版本，按当前管理范围校验 owner，再生成可解析的真实 share_token；二维码固定进入内容阅读页。`GET /workbench/shares/:id/poster` 的路径参数必须为真实分享令牌，并验证分享仍有效以及当前实际分享者或授权 owner，不能把不透明 ID 当作权限。客户端默认隐藏海报，只有服务端工作台能力确认当前内容归属可管理后才显示。普通阅读、原生分享不依赖素材管理权限。

### 分享视频播放与链接导入（2026-11-11）

内容阅读页、项目笔记与分享资料接收页使用已鉴权 POST 获取10分钟播放票据，原生播放器经 `/api/v1/shared-video/:ticket` 读取自有存储并使用 Range；每次读取仍复核账号资料和分享权限。无需新增环境变量或数据库迁移；必须在API站点合并 `ops/phase3-release/shared-video.conf` 并执行 `nginx -t`、真实Range及敏感日志校验。沿用 `PROJECT_NOTES_ENABLED` 和现有私有媒体配置。接口及生命周期见 [项目笔记接口](../docs/phase3/private-project-notes.md)。

链接导入生产路径将 MP4 上限由50MiB提高为500MiB，并使用权限为0600的临时文件流式下载与转存；图片保持10MiB。临时目录沿用操作系统 `TMPDIR`，部署需为单个最大视频及转存过程预留磁盘空间。旧字节数组抓取接口仍保留原限额用于现有其他调用，不用于新的大视频导入。任务总窗口20分钟、来源下载最多15分钟，长媒体保存期间心跳续租且单次续租最多5秒；MP4累计最多10000个atom并支持取消。过期媒体仅由用户显式重试后重新解析，结果不明的付费解析仍不可重试。方案和限制见 [导入方案](../docs/phase3/content-import-plan-20261027.md)。

已发布内容仍调用 `POST /api/v1/miniprogram/tracking/media/:id/signed`，响应保持 `{url, expires_at}`，但地址改为统一的 `/api/v1/shared-video/:ticket`；不再把带不了登录头的原生播放器导向全局资料门禁下的旧媒体路径。该POST显式要求登录与未封禁；播放GET逐次要求完整资料及当前有效已发布内容引用，内容撤回后拒绝。公开内容播放依赖 `ContentEnabled` 与 `VideoEnabled`，独立于私人项目开关。

### 首次未登录浏览边界（2026-11-11）

首页、模板广场、找设计师列表只读接口按GET完整路径允许匿名：`/templates/featured`、`/templates/tab-config`、`/templates`、`/templates/search`、`/inspirations`、`/designers`（均位于 `/api/v1/miniprogram`）。详情和写操作仍执行原登录/登记门禁，不按目录前缀放行。

匿名tracking entry/events/shares仅用于这三个公开route，并验证entry临时凭据的匿名归属；登录后的事件仍核对账号和服务器entry route，受保护route保持原资料完整度要求。无需新增环境变量或数据库迁移。修复与发布证据见 [首次浏览审核修复](../docs/phase3/review-guest-cold-start-20261111/README.md)。

### AI 预览与账号鉴权

公开 AI 价格及已发布工具定义采用精确 GET 路径允许匿名；AI 执行、上传和个人任务保留有效账号鉴权，不再要求头像昵称。其他分享内容的完整资料门禁不变，无数据库或环境变量变更。详细路径、状态码与跟踪边界见 [AI 访问契约](../docs/api/ai-preview-access.md)。


### 工作台复用本站分享链接

工作台启用时，`GET /api/v1/miniprogram/workbench/context` 返回 `content_reuse_enabled`。已认证的编辑者可调用 `POST /api/v1/miniprogram/workbench/reuse-content`，提交 `source_url`、`owner_id`、`rights` 和 `idempotency_key` 创建草稿。源内容固定为该分享对应的版本，编辑者须拥有源内容的管理权，且新草稿使用同一内容归属。

## 小程序用户文本审核

模板广场、公开笔记和同事合集评论，项目笔记及交付包反馈，设计师回复，订单评价，设计师作品编辑与发布，以及工作台内容和合集的公开发布使用微信小程序文本内容安全接口 `msgSecCheck` v2。接口复用服务端的 `WECHAT_APPID`、`WECHAT_APPSECRET` 及小程序令牌缓存。审核主体来自登录账号的服务端 OpenID，评论使用场景 2，创作内容使用场景 4。授权代发布时仅查询实际发布账号，原作者及历史署名不变。

| 返回 | 含义 | 写入 |
| --- | --- | --- |
| 成功 | 微信明确判定通过 | 继续现有权限和版本校验后写入 |
| HTTP 422 | 内容未通过审核 | 只提示「内容含违规信息，请修改后重试」 |
| HTTP 428 | 工作台发布账号未绑定微信 | 提示绑定，保留草稿，不借用原作者身份 |
| HTTP 503 | 微信审核服务暂不可用或身份无法核验 | 只提示稍后重试 |

私有草稿保存、读取旧内容和已有发布结果的幂等重放不触发审核。本节涉及文本。头像图片使用下述审核流程，其他图片、视频、附件及历史内容治理需要单独验证。


## 小程序头像图片审核

`PUT /api/v1/miniprogram/profile/avatar` 接收当前用户从参考图上传接口取得的 JPG 或 PNG 地址。服务端对图片发起微信 `mediaCheckAsync` v2 资料审核。仅经过验签、解密且确认通过的微信回调可以更新头像。待审、超时或未通过时继续使用当前头像。管理员主动更换头像时，当前用户此前的待审申请随同一次事务失效，保留原请求和回调标识；仅保存其他资料或头像未变不影响审核。

| 请求或返回 | 行为 |
| --- | --- |
| `{ "avatar": "<上传地址>" }` | 提交头像，重复提交同一张待审图片复用原申请 |
| `{ "avatar": "<上传地址>", "check_only": true }` | 查询申请状态，不创建或恢复旧申请 |
| HTTP 428 | 需要校验当前微信会话，使用新取得的 `wx.login` code 在同一头像的提交请求中带上 `wechat_code`；已绑定账号须匹配本人微信，未绑定账号不得使用已属于其他账号的微信身份，校验不改变业务账号绑定 |
| HTTP 202 / 200 | 审核中 / 审核已通过且头像已保存 |
| HTTP 409 / 422 / 503 | 申请已替换 / 审核未通过 / 审核暂不可用或超时 |

`GET /api/v1/miniprogram/profile` 可返回 `avatar_review_status`，包含 `pending`、`approved`、`rejected`、`failed` 或 `expired`。既有头像和暂无申请的账号仍可正常读取资料。

部署前核对同一 AppID 的微信公众平台消息推送配置。现有 `POST /api/v1/wxmsg/push` 接收安全模式 JSON，使用现有 `VIRTUAL_PAY_MESSAGE_TOKEN` 和 `VIRTUAL_PAY_MESSAGE_AES_KEY`（或相同来源的证书目录配置）。`wxa_media_check` 和支付事件分别处理。发布验证应使用真机提交正常与被拦截的测试图片，并核对旧头像在审核通过前保持可见。数据库新增 `profile_avatar_reviews` 表，回退应用代码时可保留该表供恢复和核对。
