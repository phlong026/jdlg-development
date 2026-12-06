# 客户跟踪恢复候选验收规格（2026-12-06）

## 目标

从 `0388bd5a14f2711f464672b95c0044ea7e548a35` 仅移植两类已确认改动：

1. 微信身份、登录归并/隔离及配套小程序能力。
2. 分享人接收固定方案版本查看提醒及通知去重。

候选基线为 `origin/main` 上的生产基线 `a081fda2f89d3ddc671de16ee5630cde934115bd`，并在其之上保留 PR #97 的 `4e5d83d8037e8e97bef7cf327e08e69e9a645a77`。不整树覆盖旧发布树，不恢复与上述两类能力无关的历史差异。

## 红测范围

以下行为测试在移植前必须失败：

- `verification/customer-tracking-restore-red.test.js`：核对服务端身份签发、入口身份隔离、微信登录归并、方案查看提醒及通知合并的实现和测试是否存在。
- `CGO_ENABLED=0 go test ./tracking ./route ./notification`（`service/`）：确认当前基线自身可运行，用于区分环境失败与能力缺失。
- `npm run check:tracking`（`miniprogram/`）：确认 TS/JS 运行副本同步。

## 行为证据

补丁自身覆盖匿名原上报、有效/失效身份句柄、账号切换、历史会话归并、主体会话隔离、分享人与指定版本查看、目录不提醒、撤回/过期/删除访客后的资格失效、站内通知与既定渠道模板、同分享窗口去重，以及微信身份开关缺省关闭。

## 数据库与开关

不新增 schema、不改授权路径、不回填历史数据。复用现有 `identity` 链接、`notice_event`、通知合并表和既有事件查询索引。`TRACKING_WECHAT_IDENTITY_ENABLED` 默认关闭，启用还要求独立 `TRACKING_WECHAT_IDENTITY_KEY` 至少 32 字节；查看提醒沿用 `BROWSE_NOTIFICATIONS_ENABLED` 和 `BROWSE_NOTICE_MERGE_WINDOW`。

## 候选验证结果

- 红测：在 #97 基线上运行 `verification/customer-tracking-restore-red.test.js`，两项均失败；同一基线的 Go 定向三包通过，证明缺口是功能缺失而非环境失败。
- 绿测：候选上同一红测 2 项通过；`service` 内 `CGO_ENABLED=0 go test ./tracking ./route ./notification` 通过；`miniprogram` 内 95 项 tracking 测试通过且 `REPORT_TEST_NODE_MODULES=<shared runtime> npm run check:tracking` 通过。
- 扩大验证：候选分支除既有无关的 `service/report` `Fatalf` 格式参数顺序编译失败外，其余 Go 包全量测试通过；排除该既有失败包后 `go vet` 和 `go build ./...` 通过。该文件相对 #97 无差异。
- 数据兼容：候选相对 #97 没有 `.sql`、migration 或 schema 目录变更；运行时继续写入既有 tracking records 的 `identity`、`note_view`、`note_open`、`notice_event` 和通知合并表。
- 开关语义：微信身份默认关闭，开关开启但独立密钥缺失或短于 32 字节时仍保持关闭；查看提醒继续受浏览通知总开关、合并窗口和访客模板外发配置控制。
- 服务号依赖：候选只复用既有站内提醒、绑定版本/签名校验、访客模板映射和 `OFFICIAL_ACCOUNT_DELIVERY_ENABLED=false` 前置；`978e3a5f` 中的消息中心扫码绑定入口及其 `officialaccount/qrcode/binding` 改动未并入。交接引用的 `b96440e1` 在本地对象库和 GitHub API 都未解析为提交，已保持不引用其代码；发布前必须由协调人澄清该 SHA 或确认其为笔误。

## 不恢复

- `0388bd5a` 第一父链上的其他业务改动。
- 旧发布树的整体文件状态。
- 生产配置、真实微信上传/体验版切换、外发配置、真实 AI 供应商调用。
- 历史数据重放或回填。

## 堆叠与发布前检查

候选分支从 PR #97 head `4e5d83d8037e8e97bef7cf327e08e69e9a645a77` 续写；草稿 PR base 必须选 `fix/agent-responses-replay-arguments-followup-20261206`。审查者先看 PR #97，再看本候选相对该 base 的增量；不要把候选直接 base 到 main，否则会把 #97 差异吞进本 PR。#97 rebase 时，先重放 #97 到新底座，再把本候选重放到新 #97 上并复核冲突。

相对 `origin/main`，候选总量包含 #97 的两个文件、139 行新增、31 行删除，以及本恢复任务的服务端微信身份/登录归并、具名查看提醒、小程序同步和回归。 stacked PR 中显示的增量只应是后者；相对 #97 的候选增量不含 #97 已有的实时分享、Agent I01、灿坤编辑器、拖拽、聊天取材或 MP4 边界重写。

合并前检查：

1. PR #97 已由其负责人审合并，且本候选 base 更新到合并后的底座。
2. 复跑红测、Go `./tracking ./route ./notification`、小程序 95 项 tracking 测试和 `check:tracking`。
3. 配置 `TRACKING_WECHAT_IDENTITY_ENABLED=true` 前生成并安全注入独立 32 字节以上 `TRACKING_WECHAT_IDENTITY_KEY`；不配置则功能保持关闭。
4. 核对 `BROWSE_NOTIFICATIONS_ENABLED`、`BROWSE_NOTICE_MERGE_WINDOW` 和访客模板外发配置；服务号真实送达只在生产配置与真实账号验收后确认。
5. 确认数据库无迁移执行项、无数据回填任务；只允许运行时按现有表写入新事实。
6. 本地验证不是生产完成。合并后仍需独立完成部署、真实微信上传/体验版、真实分享人/接收人 UAT 和隐私删除复核。

## PR #98 阻断返修

- 以 `f4c2e371` 为起点。小程序在正文渲染完成、身份和版本仍匹配时登记 `note_view`。资料包目录只返回清单，阅读回执和确认方案保持独立。客户活动显示冻结版本编号，通知投递前复核接收名单和有效成员资格。
- 实时链接推进后，服务端按页面提交的旧冻结版本登记，同时校验当前项目授权、分享状态及该版本所属笔记。历史固定链接仍可登记已展示的版本。微信身份句柄受当前开关、同意和会话约束，业务微信登录与静默换码互斥至 token 请求成功、失败或取消。
- 先红证据包括实时链接 V1 上报被拒、工作台缺少 `note_view`、成员移除后仍可投递、总开关关闭后登录仍写归并、目录端点仍写事实。小程序另复现正文未登记、旧缓存上报、撤回后迟到回包仍落盘、token 待回包时静默登录抢跑。
- 使用内存仓储、模拟微信会话和独立测试进程验证。小程序专属项目相关 745 项通过，访问跟踪 791 项通过、1 项跳过。类型、签名运行副本、跟踪构建副本及页面路由检查通过。后端相关组通过，标准全量测试的 `service/report/report_test.go` 既有格式诊断仍在，`go test -vet=off -count=1 ./...` 的全量业务断言通过。
- ARM 原生 race 检查的路由包在 `go-m1cpu` 初始化时退出。用 `GOARCH=amd64 CGO_ENABLED=1 go test -race` 重跑定向用例，`tracking`、`route`、`notification` 三包均通过。相关包 `go vet` 和后端 `go build ./...` 通过。
- 启用决策仍待独立复审。访问分析选择留在小程序本机，服务端归并依赖已验证的 openid、采集总开关与身份开关。需确认默认访问分析选择对跨设备关联的覆盖范围以及撤回后的历史归并规则。配套小程序真机弱网换码、切号和真实角色体验另行验收。
