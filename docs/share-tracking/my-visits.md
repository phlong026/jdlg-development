# 小程序客户查看逐次记录

`GET /api/v1/miniprogram/tracking/my-visits` 为设计师工作台“客户查看”提供逐次访问卡片。

## 权限和范围

- 设计师工作台发布的笔记（包括公开发布的图文、视频和文档）在客户确认头像、昵称并实际看到正文后，按当前登录账号登记本次浏览。取消登录、仅打开卡片封面或内容加载失败均不登记。首页和公开模板详情可由游客完整浏览，转发模板卡片沿用同一规则。
- 客户关闭可选访问分析后，登录页的“确认并查看”只授权登记这一笔具名打开。服务端按相同的访问 ID 去重，不采集这一笔的停留时长、视频进度或后续页面。普通浏览分析的开关维持客户选择。
- 专属笔记和资料包在客户确认头像、昵称后自动记录打开时间。目录和实际打开的固定版本分别登记，项目设计师本人预览跳过。设计师可在工作台查看该项目客户的访问记录及项目动态。
- 要求真实小程序登录、活跃账号与本人分享查看权限。
- 服务端只聚合当前设计师本人创建或转发的分享链路；同归属空间内其他员工的分享不会进入结果。
- 路由与客户榜共同受 `TRACKING_MY_CUSTOMER_VIEW_ENABLED=true` 控制。
- 返回历史标题、封面和状态投影，不返回内容正文、客户手机号、管理端客户 ID 或分享凭据。

### 笔记阅读接口

`GET /api/v1/miniprogram/tracking/contents/:id/versions/:version` 按服务端保存的内容来源判断登录要求。工作台笔记成功响应的 `data.requires_login` 为 `true`。需要登录或补资料时分别返回 HTTP 401 或 428，响应头 `X-Content-Requires-Login: 1` 供小程序识别。旧卡片只需原有的笔记 ID 和版本，分享链接中的参数不能覆盖该规则。模板详情原有接口独立于笔记阅读接口。

关闭可选分析后，已确认的笔记阅读器可用单次随机 ID 调用 `POST /entry`，传入 `consent_version=workbench_view_v1`。随后 `POST /events/batch` 只接受该 ID 对应的一次 `page_view`。两次调用均要求当前账号的签名。`client_instance`、`event_id`、`page_view_id` 使用同一个本次打开 ID。该凭据仅用于当前笔记，不用于后续会话或分享分析。

## 查询参数

支持 `start/end/as_of/limit/cursor/share_cursor/q/intent/channel`。时间使用 RFC3339Nano。

`channel` 可选：`app_message`、`timeline`、`code_link`、`direct`、`unknown`。`cursor` 绑定账号、租户、授权空间、时间、来源、搜索、意向和分享分段，不能跨筛选条件复用。

## 返回口径

每个 `page_view` 形成一张卡；`visible_segment` 和视频心跳只补充时长、观看进度，不增加访问次数。列表按 `occurred_at` 倒序，时间相同按 `view_id` 稳定排序。

顶层返回 `items/next_cursor/as_of/metric_version/share_window`。每个 `items[]` 包含：

- 访问标识：`view_id/session_id/occurred_at/share_id`。
- 素材投影：`route_key/content_id/content_version/title/cover/type/status`。素材已失效时只返回可授权的历史投影，不回读正文。
- 客户投影：`visitor`，字段与现有 `Visitor` 一致，包含 `visitor_key/nickname/avatar_url/identity_state/intent`。
- 本次指标：`visible_ms/video_watch_ms/progress_pct/progress_available/content_page_views`。
- 来源：`source.kind/source.channel`。

专属卡片的逐次记录带 `kind=note_view`、`project_id`、`project_name` 和打开时间，具体方案另有固定 `version_id` 与 `revision`。目录访问没有版本号。该类记录只进入本人项目的默认访问清单，按时间与公开访问一起分页。选择公开素材、微信来源或更早公开分享分段时，仅显示对应范围的记录。

项目查看在所选时间范围展示最近 100 条。返回 `project_activities_truncated` 时，工作台提示当前展示最近项目摘要，可以缩短查询日期。专属方案的访问卡不展示公开内容的停留时长、播放进度和累计次数。

- `visible_ms`：该次访问在前台有效可见的去重时长。
- `video_watch_ms`：该次访问内合规播放样本累计的观看时长。
- `progress_pct`：由服务端验收后的 `played_ranges` 去重覆盖率计算，封顶 100。
- `progress_available`：是否存在可解释的视频覆盖数据；为 false 时客户端不显示视频进度。
- `content_page_views`：当前筛选时间及来源范围内，该访客查看同一素材版本的有效次数。
- `source.kind/channel` 区分入场来源和微信渠道。已核实属于本账号的逐次分享阅读可标作“来自我的分享”。按客户汇总中单独纳入的项目客户没有该标记。匿名访客标识、已登录但未设置昵称，以及业务联系授权分开显示。
- 访客详情沿用 `my-visitors/entries` 的 `customer_handoff.contact_ready` 提示账号手机号的当前联系资格。客户在当前待跟进线索选择仅在线时，该字段为假。缺少字段时显示未核实。是否可转线索继续以 `can_convert_lead` 和服务端复核为准。
- 公开作品和合集在后台为好友和朋友圈分别签发分享卡片。微信入口在相应卡片有效时开放，分享失败可留在原页重试。发起分享与客户实际打开分别记录。复制合集链接使用追踪凭证。既有普通链接仍可打开，阅读不会产生追踪访问。
- `share_window`：当前最多 400 条本人分享的统计分段；使用 `share_cursor` 查看更早分段。
