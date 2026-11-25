# 分任务评审与验证记录

原开发日期：2026-11-24；恢复整合与重新验证日期：2026-11-25（北京时间）。仓库 `phlong026/jdlg-development`，分支 `feat/designer-workbench-authorization-20261124`，草稿 [PR #64](https://github.com/phlong026/jdlg-development/pull/64)。

## 来源与分任务提交

原临时工作区在续作时已不可用。本轮从 GitHub 已保存的三个功能提交恢复完整源码，再整合当前 `main@d37e0d1aede166316621f2107d11de01c414636d` 并重新验证。原临时整合提交不作为本轮源码或测试证据。

| 任务 | 开发与专项评审 | 提交 |
| --- | --- | --- |
| 后端授权、门禁与写作计费 | 后端实现；主代理与小程序代理复核事务、会话、归属；后端独立复核写作计费 | `0f6eaa1` |
| 后台机构与成员管理 | 管理端实现；主代理复核实际页面、接口、状态、导航 | `af897a7` |
| 小程序工作台入口及撤权 | 小程序实现；管理端交叉评审，并负责合集/资料库使用中撤权 | `7dbc943` |
| 当前主分支整合 | 项目和合集分别处理并互审；后端审查新增分页、统计、分享历史和批量撤销入口 | 单独整合提交 |
| 上传并发 CI 回归修复 | 后端定位真实上传目录与测试锁条带不一致；主代理独立复核并重跑强制碰撞场景 | 单独测试修复提交 |
| 发布说明与候选名单 | 主代理基于源码整理，后端复核事实及候选 SQL | 本目录的独立文档提交 |

专项评审已处理机构局部更新并发覆盖、客户阅读与创作者许可耦合、文案继续对话进入付费通道、撤权后的编辑与异步回填、原项目范围复验、账号合并预检错误分类等问题。

## 本轮已执行的本地验证

- 后端：`go test ./route ./model ./tracking . -count=1` 通过。新增主分支后端接口另经只读专项评审和 36 个顶层定向测试，全部通过。项目列表/计数限定 tenant、owner、actor；成员、分享历史及批量撤销继续绑定当前项目。新增入口均继承完整机构门禁，客户交付读取路径保持独立。
- 管理端：`npm test` 的类型、路由检查及 794 项页面测试全部通过，0 跳过、0 失败；`npm run build` 通过。
- 小程序：`node --test tests/*.test.js` 共 2,272 项：2,229 通过、43 跳过、0 失败。43 项跳过均涉及当前环境缺少微信原生 WXML 编译器，未记为通过。TypeScript 0 错误，运行文件、签名生成一致性检查通过；前后端 82 条路由一致（24 公开、58 排除）。
- 整合交叉回归：项目七组 476/476 通过，管理端代理独立复跑项目五组 371/371 通过；合集三组经开发和独立复核均为 62/62。均无跳过。包括保存回执、媒体撤权、成员/分享恢复，以及列表封面 403 后刷新原归属和第一页、避免旧项目卡片再次出现的回归。

## CI 上传并发回归修复

小程序提交同步后的运行 45556363768 中，原有 `TestSlowPartDoesNotBlockAnotherUploadStatus` 在竞态检测模式失败。已确认测试误用上传目录的父目录判断锁条带，导致测试认为独立、实际冲突；重选指纹还使用了非十六进制字符。仅修复测试准备和失败清理，保留原 300 毫秒隔离断言及产品锁实现。

使用临时 Go overlay 强制真实条带碰撞时，修改前复现同一失败，修改后同场景 `-race -count=3` 通过，正常场景 `-race -count=10` 通过。主代理另独立执行一次强制碰撞验证通过。最终分支 CI 会重新运行完整竞态检查。

## 真实 MySQL 验证

后端提交 `0f6eaa1` 的 [CI 运行 45331217189](https://github.com/phlong026/jdlg-development/actions/runs/45331217189) 已确认四项数据库测试实际执行并通过，没有跳过：

- `TestWorkbenchAuthorizationMySQLSeatConcurrencyAndReuse`：20 个并发开通请求恰好 10 成功；停用后复用、满额重新启用受限。
- `TestWorkbenchAuthorizationMySQLCrossOrganizationAndFreshStatus`：同用户跨机构并发、暂停/到期/封禁状态、释放名额。
- `TestWorkbenchAuthorizationMySQLUserFilterParityAndNoImplicitGrant`：认证不自动授权，未认证用户可获许可，批量状态、筛选与历史记录选择一致。
- `TestWorkbenchAuthorizationMySQLConcurrentPartialRenewalAndPause`：并发续期和暂停同时保留正确结果。

CI 使用 MySQL 8.4.7 和 `go test -race`，测试只连接任务专用数据库并创建/删除自己的随机测试库，不读取应用 `MYSQL_DSN`。没有连接生产数据库。本轮最终远端检查以 [PR Checks](https://github.com/phlong026/jdlg-development/pull/64/checks) 对应最终提交为准；不将较早的运行结果当作最终提交的 CI 结果。

## 可复现命令

```bash
# 后端（CI 固定 Go 1.27.2）
cd service
go test -count=1 ./aivideostudio ./contentimport ./tracking ./route ./model .
go test -race -count=1 ./aivideostudio ./contentimport ./tracking ./route ./model

# 使用任务专用临时数据库及可创建临时库的测试账号。
WORKBENCH_AUTH_MYSQL_TEST_DSN='root@tcp(127.0.0.1:3306)/jdlg_workbench_test?parseTime=true' \
  go test -race -count=1 -v ./model -run TestWorkbenchAuthorization

# 管理端
cd ../background
npm ci --ignore-scripts --no-audit --no-fund
npm test
npm run build

# 小程序
cd ../miniprogram
npm run typecheck
node --test tests/*.test.js
npm run check:tracking
npm run check:auth-signer
npm run check:tracking-routes
```

## 验收边界

本地及 CI 自动化验证不替代微信开发者工具编译、真机微信登录、正式支付/AI 供应商调用及生产授权名单验收。原生 WXML 编译器不可用的用例按测试框架报告跳过，不能记为通过。

用户于 2026-11-25 确认继续将代码同步到原公开仓库并更新草稿 PR。本次同步不包含合并主分支、生产部署、发布小程序或替真实用户开通/撤销授权。
