# 小程序客户查看逐次记录

`GET /api/v1/miniprogram/tracking/my-visits` 为设计师工作台“客户查看”提供逐次访问卡片。

## 权限和范围

- 首次使用的客户登录并保存头像、昵称后，即可查看工作台笔记与专属方案。已有完整资料的账号直接阅读。小程序使用当前有效会话核验服务端资料，换一张卡片无需客户再次操作。工作台公开发布的图文、视频和文档也遵循此规则。首页和原公开模板详情支持游客浏览。
- 正文成功显示后自动按当前账号、分享来源和内容版本登记本次打开。取消登录、仅看到封面或内容加载失败均不登记。关闭可选访问分析时仍记录一次具名打开，停留时长和视频进度遵循客户的关闭设置。网络重试使用同一访问 ID 去重。
- 专属笔记、资料包目录和实际打开的方案版本分别登记。项目设计师本人预览跳过。打开方案不会更改其待确认状态。
- 要求真实小程序登录、活跃账号与本人分享查看权限。
- 服务端按内容聚合，与管理台把归属选到这位设计师时一致：当前设计师内容（含显式查看授权的归属）的全部客户访问都进入结果，不论经本人分享、同事分享还是客户直接打开；本人真正发出去的分享带来的访问也进入结果（机构设计师分享的是机构内容）。仅被本人转发过的其他内容只保留经本人分享的那部分。设计师访问自己的内容不计。客户榜（`my-visitors`）、访客详情（`my-visitors/entries`）与素材热度（`my-content-stats`）使用同一范围。
- 路由与客户榜共同受 `TRACKING_MY_CUSTOMER_VIEW_ENABLED=true` 控制。
- 返回历史标题、封面和状态投影，不返回内容正文、客户手机号、管理端客户 ID 或分享凭据。

### 笔记阅读接口

`GET /api/v1/miniprogram/tracking/contents/:id/versions/:version` 按服务端保存的内容来源判断登录要求。工作台笔记成功响应的 `data.requires_login` 为 `true`。需要登录或补资料时分别返回 HTTP 401 或 428，响应头 `X-Content-Requires-Login: 1` 供小程序识别。旧卡片只需原有的笔记 ID 和版本，分享链接中的参数不能覆盖该规则。模板详情原有接口独立于笔记阅读接口。

关闭可选分析后，已确认的笔记阅读器可用单次随机 ID 调用 `POST /entry`，传入 `consent_version=workbench_view_v1`。随后 `POST /events/batch` 只接受该 ID 对应的一次 `page_view`。两次调用均要求当前账号的签名。`client_instance`、`event_id`、`page_view_id` 使用同一个本次打开 ID。该凭据仅用于当前笔记，不用于后续会话或分享分析。

## 查询参数

支持 `start/end/as_of/limit/cursor/q/intent/channel`。时间使用 RFC3339Nano。`share_cursor` 已停用：结果不再按分享分段，带上该参数不产生效果。

`channel` 可选：`app_message`、`timeline`、`code_link`、`direct`、`unknown`。`cursor` 绑定账号、租户、授权空间、时间、来源、搜索和意向，不能跨筛选条件复用。

## 返回口径

每个 `page_view` 形成一张卡；`visible_segment` 和视频心跳只补充时长、观看进度，不增加访问次数。列表按 `occurred_at` 倒序，时间相同按 `view_id` 稳定排序。

顶层返回 `items/next_cursor/as_of/metric_version`。每个 `items[]` 包含：

- 访问标识：`view_id/session_id/occurred_at/share_id`。
- 素材投影：`route_key/content_id/content_version/title/cover/type/status`。素材已失效时只返回可授权的历史投影，不回读正文。
- 客户投影：`visitor`，字段与现有 `Visitor` 一致，包含 `visitor_key/nickname/avatar_url/identity_state/intent`。
- 本次指标：`visible_ms/video_watch_ms/progress_pct/progress_available/content_page_views`。
- 来源：`source.kind/source.channel/shared_by_me`。

专属卡片的逐次记录带 `kind=note_view`、`project_id`、`project_name` 和打开时间，具体方案另有固定 `version_id` 与 `revision`。目录访问没有版本号。该类记录只进入本人项目的默认访问清单，按时间与公开访问一起分页。选择公开素材或微信来源时，仅显示对应范围的记录。

项目查看在所选时间范围展示最近 100 条。返回 `project_activities_truncated` 时，工作台提示当前展示最近项目摘要，可以缩短查询日期。专属方案的访问卡不展示公开内容的停留时长、播放进度和累计次数。

- `visible_ms`：该次访问在前台有效可见的去重时长。
- `video_watch_ms`：该次访问内合规播放样本累计的观看时长。
- `progress_pct`：由服务端验收后的 `played_ranges` 去重覆盖率计算，封顶 100。
- `progress_available`：是否存在可解释的视频覆盖数据；为 false 时客户端不显示视频进度。
- `content_page_views`：当前筛选时间及来源范围内，该访客查看同一素材版本的有效次数。
- `source.kind/channel` 区分入场来源和微信渠道。`shared_by_me` 恒下发，只在 `kind=share` 时有意义：`true` 是本人的分享，`false` 是同事的分享（小程序标作“同事分享”）；直接访问和链接扫码固定为 `false`，以 `kind` 区分。入场分享的记录已经读不到时 `source.reason` 为 `share_unresolved`（小程序标作“分享人未确认”，不猜是谁的链接）。按客户汇总中单独纳入的项目客户没有来源。匿名访客标识、已登录但未设置昵称，以及业务联系授权分开显示。
- 访客详情沿用 `my-visitors/entries` 的 `customer_handoff.contact_ready` 提示账号手机号的当前联系资格。客户在当前待跟进线索选择仅在线时，该字段为假。缺少字段时显示未核实。是否可转线索继续以 `can_convert_lead` 和服务端复核为准。转线索目前仅限经本人分享带来的客户与本人项目的客户；仅经内容可见（同事的分享、直接打开）的客户 `can_convert_lead=false` 且 `conversion_reason` 说明原因，不会让用户点了才失败。
- 公开作品和合集在后台为好友和朋友圈分别签发分享卡片。微信入口在相应卡片有效时开放，分享失败可留在原页重试。发起分享与客户实际打开分别记录。复制合集链接使用追踪凭证。既有普通链接仍可打开，阅读不会产生追踪访问。
- 结果不再按“最新 400 条分享”分段：访问按所选时间范围取数，从未真正发出去的预热分享记录不影响可见范围。单次扫描的事件数有上限（环境变量 `TRACKING_VISIT_FEED_EVENT_CAP`，默认 60000），超出时保留最近的访问；`/my-visits`、`/my-visitors`、`/my-visitors/entries` 与 `/my-content-stats` 都返回 `events_truncated=true`（小程序暂无对应提示，遇到时可缩短查询日期）。
- 「可关联客户」候选（`/my-visitors/project-customers`）与转线索保持「经本人分享」口径：展示按内容更宽，但列出即可关联、可转化，不因展示口径放宽写权限。
