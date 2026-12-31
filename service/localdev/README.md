# 本地联调环境

只连本机 Docker 里的 MySQL / Redis，**不会连接任何线上资源**。用于调试后台、跑回归检查。

## 一键启动（首次）

```bash
cd service
./localdev/dev.sh bootstrap   # up → migrate → start → seed，顺序已排好
```

之后：后端 `http://127.0.0.1:28180`；本地管理账号 `admin_local`（平台管理员）、`crm_local`（仅客户管理），口令见 `cmd/localseed/main.go` 中的 `localPassword`（仅本地、虚构）。

前端开发服务器：

```bash
cd background
VITE_DEV_PROXY_TARGET=http://127.0.0.1:28180 npm run dev -- --port 5180
```

## 回归检查

```bash
cd background
npm run check                                                   # tsc + 路由一致性
/opt/homebrew/opt/python@3.11/bin/python3.11 e2e/smoke.py        # API 契约 + 26 个路由 + 修复项的界面行为
```

`e2e/smoke.py` 会写数据（改灵石、改精选），只允许对本机地址运行。

## 隔离措施（为什么不会误连线上）

| 措施 | 说明 |
|---|---|
| `env -i` 启动 | 后端不继承当前 shell 的任何环境变量 |
| `JDLG_LOCAL_ENV_FILE` | 只加载 `localdev/local.env`，**不读取** `service/.env.local`（里面可能有真实密钥） |
| 不配置外部集成 | 微信支付 / 虚拟支付 / COS / AI 供应商 / 企微全部走"未配置"分支，无线上副作用 |
| 种子工具护栏 | `cmd/localseed` 在 DSN 主机不是 `127.0.0.1` / `localhost` 或 `ENV=production` 时拒绝运行 |
| E2E 护栏 | `e2e/smoke.py` 对非本机地址直接拒绝，且没有放行开关 |

## 常见问题

- **端口被占用**：默认后端 `28180`、MySQL `13306`、Redis `16379`、前端 `5180`。后端的日志不在 stdout，在 `service/APPlog/` 按天文件里。
- **启动顺序**：必须先 `migrate` 再首次 `start`——白名单自动迁移 `management_crm_link_intent_up.sql` 依赖 `management_crm_link` 表，顺序反了首次启动会报错（仅日志，不影响运行）。`bootstrap` 已处理。
- **排序规则**：不要给 MySQL 加 `--collation-server`，否则建库与建表的排序规则混用，触发 `Illegal mix of collations`。
- **重置**：`./localdev/dev.sh reset` 删除本地数据卷。

## 甲第 Agent 离线核验

从 `service` 目录执行。使用本机 Docker 的 Unix 套接字和已缓存的 Go 依赖。先准备本机的 `mysql:8.4.7`、`debian:bookworm-slim` 镜像。构建步骤会下载 CI 所用的系统依赖和固定摘要的 pypdf，只把 Dockerfile 送入构建器。重复验证时可复用已构建的镜像。

```sh
docker build --pull=false -t jdlg-agent-offline:local - < localdev/agent-runtime.Dockerfile
bash localdev/agent-offline.sh "$FONT_DIR" "$CHECKED/packets"
```

- `FONT_DIR` 是私有静态字体目录，包含 `NotoSansSC-Regular.ttf`、`NotoSerifSC-Regular.ttf`、`NotoSerifSC-SemiBold.ttf`。两项参数都用绝对路径。使用[受信编译器](../cmd/agent_room_review/DELIVERY.md#离线准备可信资料)准备单个项目的 `packets`。不要把用户文件、字体或运行快照放进仓库或镜像。
- 脚本仅把测试二进制、选定的迁移和 PDF 脚本、三份字体与一个证据包复制到一次性容器。测试与临时数据库共用无外网接口的回环网络。环境取自 [agent-offline.env.example](agent-offline.env.example)，签名和执行上下文的测试密钥仅在内存中生成。没有实际 COS、外部模型、真实扣费或生产写入。结束后停止自建容器。
- 运行检查覆盖真实的 Ghostscript 拆页、报告与方案册自检、预览、归档表、回滚保护、房间索引和错误页拒绝。这里的房间检查验证约束包可以载入，不能证明新用户的原图与包一致。需要从原始 PDF、对话、清单到续跑和下载的完整验证时，按[双工作流回放说明](../../docs/agent/甲第助手-双工作流离线回放.md#同时核对新会话的空间入口)运行 `bash localdev/agent-replay.sh "$NEW_OUTPUT"`。新任务的原件核验和逐镜恢复测试需先按[测绘与构造补证说明](../cmd/agent_room_review/SURVEY_EVIDENCE.md)为回放页和服务页分别构建资料包。

### 服务环境与离线环境的差别

服务配置项见 [env.example](../env.example)。实际服务由运维注入专用密钥、可读图的模型、定价和存储，不能把离线配置当作服务配置。额外工具按名称授权。开启 `build_document` 并通过依赖检查后，服务同时注册 `review_space`。受控室内任务需要当前用户和原页完全匹配的只读资料包，纯彩平可独立执行。

逐页编辑依赖两个已审核的数据表、私有对象存储和旧稿迁移。只有核实所有节点完成迁移后才能将 `AGENT_PAGE_BOOK_MIGRATION_COMPLETE` 置为 1。材料预览使用独立密钥、受限 Linux 渲染器和中文字体。材料历史另需专用私有桶、独立游标密钥和单独核准的 [历史表](../schema-review/agent_material_history_v1.sql)。默认不开启写入。此目录脚本不会向已有环境执行迁移、投放证据包或更改服务开关。

回退时保留原图、资料包及在途任务的版本和账目。先停止新派发并完成对账，再按原版本切回。已产生数据的逐页或历史表不能随意删除。
