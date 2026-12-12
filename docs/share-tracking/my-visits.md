# 小程序客户查看逐次记录

`GET /api/v1/miniprogram/tracking/my-visits` 为设计师工作台“客户查看”提供逐次访问卡片。

## 两端核对人数

在管理后台「分享访问记录 → 客户查看」选择相同的跟进归属，关闭意向、搜索等额外筛选。工作台和后台选择相同的北京时间自然日、来源和查询截止时间。两端权限相同、记录完整时，按下表核对。

| 要核对的数字 | 工作台 | 管理后台 |
| --- | --- | --- |
| 看过公开内容的账号 | `identified_count - project_only_count` | `identified_count` |
| 仅打开本人专属项目的账号 | `project_only_count`，缺省为 0 | 公开访问报表不包含 |
| 匿名访客 | `anonymous_count`，按匿名标识去重 | `anonymous_count` |
| 查看次数 | `view_count`，公开页面与项目查看合计 | 默认把同一访客在同一自然日内间隔不超过 30 分钟的访问合为一张卡，卡片数不能代表查看次数 |

两份工作台列表都先按筛选条件去重、统计，再分页。同一账号查看公开作品和专属项目时只计入公开账号一次。看过多个设计师作品的同一账号，在各自有权的工作台都可出现，机构总人数需在整个范围内重新去重。设计师可能另有授权归属，或经本人转发带来其他机构素材的访问，单选某一归属未必覆盖同一范围。意向也按各自可见事实计算。

例如受控样本中 101 同时看过作品和专属项目，102 只看项目，103 只看作品，另有一位匿名访客看作品。工作台为 3 个账号、1 个匿名标识、5 次查看，公开内容为 2 个账号。后台为 2 个账号、1 个匿名标识。

一旦出现 `events_truncated` 或 `project_activities_truncated`，当前汇总只涵盖已加载记录。先缩短时间范围并再次检查提示。意向窗口可能大于所选日期，不得把截断后的结果或多个日期的去重人数之和作为完整客户数。

## 权限和范围

- 首次使用的客户登录并保存头像、昵称后，即可查看工作台笔记与专属方案。已有完整资料的账号直接阅读。小程序使用当前有效会话核验服务端资料，换一张卡片无需客户再次操作。工作台公开发布的图文、视频和文档也遵循此规则。首页和原公开模板详情支持游客浏览。
- 正文成功显示后自动按当前账号、分享来源和内容版本登记本次打开。取消登录、仅看到封面或内容加载失败均不登记。关闭可选访问分析时仍记录一次具名打开，停留时长和视频进度遵循客户的关闭设置。网络重试使用同一访问 ID 去重。
- 专属笔记、资料包目录和实际打开的方案版本分别登记。项目设计师本人预览跳过。打开方案不会更改其待确认状态。
- 要求真实小程序登录、活跃账号与本人分享查看权限。
- 设计师有权查看的内容按内容归属统计。仅有转发权的机构素材限定为经本人卡片带来的有效阅读。只生成卡片不会产生访问。如果发起分享记录缺失，可用服务端签发的卡片与同一归属、账号、会话、版本、有效时间内的真实阅读核对。恢复归属沿用原访问编号，不补造发送、提醒或阅读。
- 本人预览、仅关联客户、留言、回执和确认均不新增查看。客户关联保留在项目名册。反馈保留原提交人和对应版本，已确认项目仅允许在权的指定确认人通过当前版本的调整意见重新进入修改。
- 公开页面已显示、登记请求尚在途时，开启访问分析的客户端可在 90 秒内以原始查看编号和显示时间补报。临时记录仅存在内存中，最多保留 32 条。关闭可选分析的具名笔记只完成已开始的单次登记。切换账号、授权改变或页面未成功显示均不得补记。彻底退出后不能保证恢复，旧版未上报的访问也无法凭空还原。
- 路由与客户榜共同受 `TRACKING_MY_CUSTOMER_VIEW_ENABLED=true` 控制。
- 返回历史标题、封面和状态投影，不返回内容正文、客户手机号、管理端客户 ID 或分享凭据。

### 笔记阅读接口

`GET /api/v1/miniprogram/tracking/contents/:id/versions/:version` 按服务端保存的内容来源判断登录要求。工作台笔记成功响应的 `data.requires_login` 为 `true`。需要登录或补资料时分别返回 HTTP 401 或 428，响应头 `X-Content-Requires-Login: 1` 供小程序识别。旧卡片只需原有的笔记 ID 和版本，分享链接中的参数不能覆盖该规则。模板详情原有接口独立于笔记阅读接口。

关闭可选分析后，已确认的笔记阅读器可用单次随机 ID 调用 `POST /entry`，传入 `consent_version=workbench_view_v1`。随后 `POST /events/batch` 只接受该 ID 对应的一次 `page_view`。两次调用均要求当前账号的签名。`client_instance`、`event_id`、`page_view_id` 使用同一个本次打开 ID。该凭据仅用于当前笔记，不用于后续会话或分享分析。

### 项目成员查看

`POST /api/v1/miniprogram/project-notes/member-projects/:id/versions/:version/views` 传入 `event_id` 和展示时的 `actor_id`。正文显示后才提交。服务端再次检查当前账号、成员资格、项目权限和该版交付状态。相同事件重试去重，目录、预取、媒体读取和设计师预览不登记为方案阅读。没有分享人的项目内查看不触发分享卡通知。

## 查询参数

支持 `start/end/as_of/limit/cursor/q/intent/channel`。时间使用 RFC3339Nano。`share_cursor` 已停用：结果不再按分享分段，带上该参数不产生效果。

`channel` 可选：`app_message`、`timeline`、`code_link`、`direct`、`unknown`。`cursor` 绑定账号、租户、授权空间、时间、来源、搜索和意向，不能跨筛选条件复用。

## 返回口径

每个 `page_view` 形成一张卡；`visible_segment` 和视频心跳只补充时长、观看进度，不增加访问次数。列表按 `occurred_at` 倒序，时间相同按 `view_id` 稳定排序。

顶层返回 `items/next_cursor/as_of/metric_version` 和上表中的统计字段。每个 `items[]` 包含：

- 访问标识：`view_id/session_id/occurred_at/share_id`。
- 素材投影：`route_key/content_id/content_version/title/cover/type/status`。素材已失效时只返回可授权的历史投影，不回读正文。
- 客户投影：`visitor`，字段与现有 `Visitor` 一致，包含 `visitor_key/nickname/avatar_url/identity_state/intent`。
- 本次指标：`visible_ms/video_watch_ms/progress_pct/progress_available/content_page_views`。
- 来源：`source.kind/source.channel/shared_by_me`。

专属卡片的逐次记录带 `kind=note_view`、`project_id`、`project_name` 和打开时间，具体方案另有固定 `version_id` 与 `revision`。资料包目录没有版本号。新记录的 `view_source` 使用 `project`、`share`、`package` 区分项目内、分享卡和资料包。没有来源字段的历史记录保留原标签。该类记录只进入本人项目的默认访问清单，按时间与公开访问一起分页。选择公开素材或微信来源时，仅显示对应范围的记录。

项目查看在所选时间范围展示最近 100 条。返回 `project_activities_truncated` 时，工作台提示当前展示最近项目摘要，可以缩短查询日期。专属方案的访问卡不展示公开内容的停留时长、播放进度和累计次数。

- `visible_ms`：该次访问在前台有效可见的去重时长。
- `video_watch_ms`：该次访问内合规播放样本累计的观看时长。
- `progress_pct`：由服务端验收后的 `played_ranges` 去重覆盖率计算，封顶 100。
- `progress_available`：是否存在可解释的视频覆盖数据；为 false 时客户端不显示视频进度。
- `content_page_views`：当前筛选时间及来源范围内，该访客查看同一素材版本的有效次数。
- 来源与后台共用 `source.kind/channel` 规则。来源缺失、分享凭证无效、过期、不匹配或已撤销的公开访问标为未确认。分享关系使用 `share_relation=self/colleague/other`。仅核实同一有效机构的成员可标为同事。无法确认分享人时用 `source.reason=share_unresolved`。来源筛选同步应用到按次、按人和详情，指定公开渠道时排除专属项目。
- 访客详情沿用 `my-visitors/entries` 的 `customer_handoff.contact_ready` 提示账号手机号的当前联系资格。客户在当前待跟进线索选择仅在线时，该字段为假。缺少字段时显示未核实。是否可转线索继续以 `can_convert_lead` 和服务端复核为准；可转范围与客户查看一致（见上），未通过联系授权时 `conversion_reason` 说明原因。
- 公开作品和合集在后台为好友和朋友圈分别签发分享卡片。微信入口在相应卡片有效时开放，分享失败可留在原页重试。发起分享与客户实际打开分别记录。复制合集链接使用追踪凭证。既有普通链接仍可打开，阅读不会产生追踪访问。
- 结果不再按“最新 400 条分享”分段：访问按所选时间范围取数，从未真正发出去的预热分享记录不影响可见范围。单次扫描的事件数有上限（环境变量 `TRACKING_VISIT_FEED_EVENT_CAP`，默认 60000），超出时保留最近的访问；`/my-visits`、`/my-visitors`、`/my-visitors/entries` 与 `/my-content-stats` 都返回 `events_truncated=true`（小程序提示仅统计了部分记录，可缩短查询日期）。
- 「可关联客户」候选（`/my-visitors/project-customers`）与转线索和客户查看同一口径（2026-12-08 用户拍板放开）：我的内容上的客户（经我的分享、同事的分享、直接打开）都可关联项目、可转线索；业务联系授权与联系资格门禁照旧由服务端状态决定。匿名访客仍不可关联。
