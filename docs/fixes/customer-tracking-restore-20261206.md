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

## 不恢复

- `0388bd5a` 第一父链上的其他业务改动。
- 旧发布树的整体文件状态。
- 生产配置、真实微信上传/体验版切换、外发配置、真实 AI 供应商调用。
- 历史数据重放或回填。
