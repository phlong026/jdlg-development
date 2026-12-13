# 公开项目合集服务边界与接口

2026-12-13 更新。本文记录组织内公开合集与成员筛选、原目录恢复、单篇归类及团队共享阅读的后端契约。[合集、批量整理与标签扩展](collection-tags-20261128/README.md)

## 1. 数据和权限边界

- 合集保存有序的 `(content_id, content_version)` 引用。手动新增作品须与合集同归属。复制时仅由服务端核验并记录跨归属的固定版本来源，不复制原作品正文和媒体。
- 合集的管理者是创建它的当前账号。读取、修改、预览、发布、撤回和删除同时检查账号及 `owner_id` 范围。
- 管理权和公开展示权分开。管理端使用 `Scope.Manage` 及归属授权；已发布读取不依赖创建者当前的编辑权，但每次都重新检查合集状态及每个原作品的当前公开可用性。
- 管理端允许同归属的私有文档以 `content_version: 0` 加入合集，管理结果用 `type: "document"` 标识，零版本字段可能省略。文档来源是当前工作台条目，文档预览仍要求原有的工作台授权。
- 普通作品引用已发布版本。普通私密草稿可通过新增整理接口以版本0内部归类，后续完整保存可保留已存在的这些引用；旧保存入口不能新加普通草稿。其他归属、撤回作品、只读快照和重复笔记不可加入。
- 发布预览和公开清单只包含已发布作品。文档仍保留在管理端，只有文档的合集可以保存为草稿。混合合集发布时，封面的位置按公开清单重新计算。
- 从合集移除项目、删除未发布合集草稿或撤回合集，都不删除原作品及原媒体。
- 已发布源失效时，服务端仍保留不可变清单中的脱敏占位，客户端隐藏失效项并保持其余内容可浏览；不返回旧标题、封面、内容标识或版本，也不自动替换成新版本。

## 2. 服务层方法

| 方法 | 用途 | 关键约束 |
| --- | --- | --- |
| `ProjectCollectionCandidates` | 分页获取可加入合集的公开作品 | 直接复用已有 `NativeReferenceCandidates`；服务端分页和授权筛选 |
| `SaveProjectCollection` | 新建或修改草稿 | 新建必须带幂等标识；修改必须带当前 `expected_revision` |
| `ProjectCollections` | 按当前账号分页列表 | 服务端按归属及创建账号精确限制 |
| `ProjectCollection` | 读取可管理合集 | 不向其他账号或其他归属暴露合集是否存在 |
| `PreviewProjectCollection` | 预览当前草稿 | 再次批量核验公开作品；预览凭证 15 分钟后失效 |
| `PublishProjectCollection` | 发布不可变清单版本 | 校验 revision、预览凭证及幂等标识；发布前再次核验公开作品 |
| `ReadPublishedProjectCollection` | 读取指定合集版本 | 清单版本不变；实时检查合集撤回和每个原作品的公开可用性 |
| `OpenPublishedProjectCollectionItem` | 从合集目录打开固定子作品 | 按清单位置重新校验合集和来源；返回合集上下文，不签发新分享凭证 |
| `ReadPublishedProjectCollectionItemContent` | 读取固定子作品正文 | 每次重验合集、清单位置及源作品；内部媒体 URL 改为合集上下文路径 |
| `ReadPublishedProjectCollectionItemMedia` | 读取固定子作品媒体 | 每次重验合集、清单位置、源作品及媒体归属 |
| `RevokeProjectCollection` | 撤回已发布合集 | 不删除原作品；撤回后所有历史合集版本均不可公开读取 |
| `RestoreProjectCollection` | 创建者将已撤回的原合集恢复为草稿 | 校验归属、修订号、幂等标识。历史发布版本继续关闭 |
| `MoveProjectCollectionItem` | 将一个固定版本移入直属子合集 | 同时检查两份合集的归属、修订号及作品的当前可用性，在同一事务中更新成员关系 |
| `DeleteProjectCollectionDraft` | 删除从未发布的草稿 | 仅 `version=0` 可执行；保留审计记录且不删除原作品 |
| `ReorderProjectCollection` | 同级合集排序。可选 `target_id` 指定同级目标，`direction` 为 -1 时插到目标之前，1 时插到目标之后。省略目标时移动一位 | 事务内重排全部同级 `sort_order`，避免重复移动产生冲突 |
| `DissolveProjectCollection` | 解散合集外壳 | 事务内将直属子合集提升一级后删除外壳；不删除原作品、子合集或固定版本 |
| `TeamProjectCollections` | 按当前工作台组织分页列出同事主动开启的母合集 | 只返回与作者同属绑定有效组织的成员；`member_id` 只用于收窄范围；团队阅读不生成客户访问记录 |
| `SetProjectCollectionTeamSharing` | 作者开启或关闭一级目录的团队共享 | 只有可管理的一级合集可改；必须带当前 `expected_revision` 和显式 `enabled`；子目录、其他账号返回错误 |
| `TeamProjectCollection` | 读取实时团队目录 | 每次重新校验根目录、实际祖先、成员资格和来源可读性；返回扁平目录，包含空目录 |
| `TeamProjectCollectionItemContent` | 读取团队目录中的图文或视频正文 | 按目录中的固定版本读取；版本 0 仅用于作者工作台草稿；每次重新校验目录祖先和来源 |
| `TeamProjectCollectionItemCoverSource` | 为团队目录生成单篇封面 | 每次重新校验目录、笔记版本与媒体归属，仅供服务端生成图片 |
| `TeamProjectCollectionItemMedia` | 读取团队正文的图片或视频 | 只接受正文实际引用且归属一致的图片/视频；不返回通用私有存储地址 |
| `TeamNoteInteractions`、`AddTeamNoteComment`、`DeleteTeamNoteComment`、`SetTeamNoteLike`、`SetTeamNoteFavorite` | 读取及修改团队笔记互动 | 每次校验当前团队授权和实际目录版本。互动按绑定组织、母合集、笔记和版本保存 |
| `CopyTeamProjectCollection` | 将可见团队目录复制为独立草稿 | 保留三级目录、空分类、同级顺序和各分类的可转存作品 |
| `CopyPublishedProjectCollection` | 复制选定的已发版本 | 只使用该版本中仍可见的作品与章节。按快照保存的父子关系建立分类 |

## 3. 版本与冲突规则

1. 创建请求用 `actor + idempotency_key` 定位；同标识、同参数返回同一合集，同标识、不同参数返回 409。
2. 草稿每次保存提升 `revision`，过期 revision 不能覆盖新数据。
3. 发布时生成新 `version`，把当时有序内容清单写入不可变版本记录，再提升草稿 `revision`。
4. 后续改顺序、添加或移除作品只改当前管理记录；重新发布形成 V2，V1 不会被静默替换。
5. 原作品发布新版本不改变已发布合集中的旧 `(content_id, content_version)` 引用。
6. 合集撤回后，创建者可以用当前 `expected_revision` 和 `idempotency_key` 恢复原目录。成功返回单个合集，`status` 为 `draft`，`revision` 增加一，`version` 保留历史序号。同账号对同一合集重试相同请求可以取得首次恢复的结果。修订号过期、重用幂等标识时参数变化或合集状态不符返回 409。
7. 恢复保留原合集 ID、各层级、封面和有序作品引用，同时记录已经撤回到哪个版本。创建者须再次预览并发布才能生成可分享的新版本。举例来说，撤回 V2 并恢复后，V1、V2 的目录、作品访问、媒体及分享链接均继续关闭，重新发布生成 V3。
8. `move-item` 请求包含 `expected_revision`、`target_id`、`target_revision`、`content_id` 和 `content_version`。草稿和私有文档显式传版本 0。成功返回 `{"collections":[源合集,目标合集],"affected_count":1}`。目标已有相同的固定版本时，只移除源关联。其他版本、其他目录中的关联及已发布清单保留；目标有新关联时其修订号也会增加。两份修订号过期或目标不在源合集下时返回 409。

**恢复功能的回退边界**。已执行恢复的合集依靠管理记录中的 `revoked_through_version` 关闭旧分享。回退小程序可保留服务端版本校验。如果需要撤回服务端变更，应保留该校验及其字段的读写，或先在受控维护窗口把所有有该标记的合集重新置为已撤回并核对旧入口，再切换到不识别此标记的版本。直接回退旧读接口可能重新打开历史版本。

公开目录和“他人”列表返回可选的 `curator_name`，取自合集创建人的展示昵称。复制后由新合集的创建人署名。昵称缺失时省略此字段，单篇作品继续使用原作者字段，访问统计沿用分享凭证。

## 4. HTTP 处理器映射（已注册）

| HTTP | 路径 | 服务方法 |
| --- | --- | --- |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/candidates` | `ProjectCollectionCandidates` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections` | `ProjectCollections` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/discover` | `DiscoverProjectCollections` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/discover/members` | `ProjectCollectionDiscoveryMembers` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections` | `SaveProjectCollection(..., "", ...)` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/{id}` | `ProjectCollection` |
| `PATCH` | `/api/v1/miniprogram/workbench/project-collections/{id}` | `SaveProjectCollection(..., id, ...)` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/preview` | `PreviewProjectCollection` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/publish` | `PublishProjectCollection` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/chapters/preview` | `PreviewProjectCollectionChapters` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/chapters/publish` | `PublishProjectCollectionChapters` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/revoke` | `RevokeProjectCollection` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/restore` | `RestoreProjectCollection` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/move-item` | `MoveProjectCollectionItem` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/reorder` | `ReorderProjectCollection` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/dissolve` | `DissolveProjectCollection` |
| `DELETE` | `/api/v1/miniprogram/workbench/project-collections/{id}` | `DeleteProjectCollectionDraft` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/team` | `TeamProjectCollections` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/team-sharing` | `SetProjectCollectionTeamSharing` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/{id}/team` | `TeamProjectCollection` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/{id}/team/folders/{folder}/items/{content}/versions/{version}/content` | `TeamProjectCollectionItemContent` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/{id}/team/folders/{folder}/items/{content}/versions/{version}/cover` | 校验团队笔记及媒体归属后返回有界 JPEG 封面 |
| `GET` / `HEAD` | `/api/v1/miniprogram/workbench/project-collections/{id}/team/folders/{folder}/items/{content}/versions/{version}/media/{media_id}` | `TeamProjectCollectionItemMedia` |
| `GET` | `/api/v1/miniprogram/workbench/project-collections/{id}/team/folders/{folder}/items/{content}/versions/{version}/interactions` | `TeamNoteInteractions` |
| `POST` | `…/versions/{version}/interactions/comments` | `AddTeamNoteComment` |
| `DELETE` | `…/versions/{version}/interactions/comments/{comment_id}` | `DeleteTeamNoteComment` |
| `POST` | `…/versions/{version}/interactions/like`、`…/versions/{version}/interactions/favorite` | `SetTeamNoteLike`、`SetTeamNoteFavorite` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/team/copy` | `CopyTeamProjectCollection` |
| `POST` | `/api/v1/miniprogram/workbench/project-collections/{id}/versions/{version}/copy` | `CopyPublishedProjectCollection` |
| `GET` | `/api/v1/miniprogram/tracking/project-collections/{id}/versions/{version}` | `ReadPublishedProjectCollection` |
| `GET` | `/api/v1/miniprogram/tracking/project-collections/{id}/versions/{version}/items/{position}` | `OpenPublishedProjectCollectionItem` |
| `GET` | `/api/v1/miniprogram/tracking/project-collections/{id}/versions/{version}/items/{position}/content` | `ReadPublishedProjectCollectionItemContent` |
| `GET` | `/api/v1/miniprogram/tracking/project-collections/{id}/versions/{version}/items/{position}/media/{media_id}` | `ReadPublishedProjectCollectionItemMedia` |
| `GET` | `/api/v1/miniprogram/tracking/project-collections/{id}/versions/{version}/items/{position}/media/{media_id}/cover` | 校验固定作品后返回有界 JPEG 缩略图 |
| `GET` | `/api/v1/miniprogram/tracking/media/{media_id}/cover` | 为已有公开作品封面返回最大 480 × 480 的 JPEG。服务端确认当前发布的作品仍引用该素材。 |

列表封面返回 `Cache-Control: private, no-cache` 和 `ETag`。客户端携带匹配的 `If-None-Match` 再次访问时，服务端重新核对权限后可返回 304。作品或合集撤回后，相应授权失效。

管理路由实现在 `service/route/project_collections.go`，必须挂到现有已签名的 workbench group，由服务端登录上下文构造 `Scope`，不得接受客户端传入 `actor`、`owner_id` 列表或 `Manage`。公开读取与既有 contentreader 一致：发布内容 GET 不要求管理权，小程序仍复用原登录／昵称门禁。公开路由只接受合集 ID、版本和目录位置，不直接读取版本记录中的原标题来绕过当前来源检查。

`reorder` 与 `dissolve` 都要求当前 `expected_revision`，过期请求返回 409，不做部分写入。`reorder` 的 `direction` 仅支持 `up` / `down`；`dissolve` 会同步撤销该外壳的公开访问，但子合集与原作品的权限、内容版本及发布状态保持不变。新端点只是增量能力，旧客户端不调用时仍按原有列表、保存、撤回和删除接口工作，响应中新增的 `sort_order` 对旧客户端为可忽略字段。

打开单个作品的 GET 在合集及发布版本仍可访问、指定位置无可打开作品时，返回 HTTP 404、`code: 404`、`msg: "合集作品不可访问"` 及 `data.reason: "project_collection_item_unavailable"`。错误只标识请求位置不可用，客户端可保留目录并继续浏览其他作品。目录本身不可访问、路径参数格式无效以及正文或媒体请求失败时，沿用各自已有的错误响应。

### 整册预览、发布与撤回

- 章节预览接收 `expected_revision` 和有序的 `chapter_ids`。每个章节须属于目标合集的下级目录、同一归属及当前管理者，且至少含一项可公开作品。整册最多 500 个作品位置。同一固定作品可出现在多个章节。
- 整册预览返回 `layout: "chapters"`、`chapters` 和 `preview_token`。每个章节的 `start`、`count` 指向扁平作品数组的连续区间，从 0 开始。私有文档和草稿留在管理视图，预览的 `excluded_count` 表示这部分条目数。
- 整册发布接收 `expected_revision`、`preview_token` 和 `idempotency_key`。后端在同一事务内复核管理权、章节修订与公开来源，按预览顺序生成目标合集的固定发布版本。章节变更时需要重新预览。重试使用同一个预览令牌和幂等键。本级与整册预览令牌分别由对应的发布入口接受。
- 整册继续使用原公开目录及作品位置接口。修改章节草稿或排序后，已发版本按发布时的清单读取。章节目录被删除，或单独发布过的章节目录被撤回后，旧整册隐藏该章节和作品，其他章节的位置仍可正确打开。恢复章节为草稿后旧卡片继续执行该次撤回。仅在整册中发布的章节随整册撤回。
- 撤回整册后，公开目录返回 404 和 `data.reason: "project_collection_withdrawn"`，客户端显示「合集已撤回」。客户阅读与追踪继续以同一合集 ID、发布版本和作品位置识别。
- 整册快照使用专门的存储状态。后端回退到本功能之前的版本时，整册卡暂不可读；此前的本级卡沿用原读取路径。部署回支持整册的版本后，仍有效的整册卡恢复读取。

### 本组织的公开合集与发布人

历史发布发现接口按登录账号当前生效的工作台组织列出其他已启用成员的公开合集。小程序「同事合集」同时展示实时目录和已发版本，见第 5.1 节。合集由创建者发布，每个合集显示最新的公开版本。服务端在每次查询时核对组织和成员资格，然后按发布日期降序分页。已登录账号失去工作台权限或有效组织资格时，两个接口均返回 403。客户收到的公开分享卡片仍通过合集阅读接口打开。

- `GET …/discover` 省略 `member_id` 时显示全部符合条件的合集。传入一个正整数成员 ID 时仅显示此人的合集。选中本人、组织外成员或已停用成员时返回空列表。无效或重复的 `member_id` 返回 400。
- 合集响应包含 `scope: "organization"`、`items` 和 `next_cursor`。按有效成员筛选时，即使该成员没有公开合集，仍返回 `selected_member` 的 `member_id` 和 `display_name`。每张卡片的 `author_id` 为字符串，`author_name` 为当前成员昵称，缺少可展示的昵称时使用「成员 #编号」。合集的 `collection_id`、`title`、`description`、`version`、`published_at`、`item_count` 和可选的 `cover.url` 来自有效发布快照。封面读取时会复核合集和作品状态。
- `GET …/discover/members` 返回可选成员，包括尚未公开过合集的人。每项含字符串 `member_id` 和 `display_name`，按成员 ID 升序排列。界面按 `member_id` 筛选，同名成员可分别选择。
- 两个接口均返回字符串 `organization_id`，并支持 `limit` 和 `cursor`，默认每页 20 项，最多 50 项。下一页传回相应接口返回的 `next_cursor`。更换发布人时从第一页开始。小程序核对响应中的组织标识，账号转组织后重新加载该组织的第一页。

## 5. 团队合集共享（T05/T06）

团队共享是作者在自己的母合集上主动开启的增量能力，默认关闭。只有当前账号可管理、且为一级目录的合集可以切换；子目录不能独立开启。开启后不生成公开版本，也不改变已有对外卡片的版本或访问记录，只允许与作者同属绑定有效组织的同事实时读取整棵目录。

### 5.1 读取与开关

- `GET …/project-collections/team` 列出同事主动开启的一级合集。支持 `limit`、`cursor` 和可选的 `member_id`：默认每页 20 项、最多 50 项；`member_id` 必须是单个正整数，重复、负数、零或非数字返回 400；选中本人、组织外或已停用成员时返回空列表。响应包含 `items`、`next_cursor`、`scope` 和字符串 `organization_id`。有效成员筛选另返回 `selected_member`。每项至少含 `collection_id`、`title`、`item_count`、`team_shared: true` 和共享人。列表中的 `version` 可保留历史公开号，`published_at` 在团队结果中表示目录更新时间。省略兼容参数时返回实时目录，其打开与复制均读取当前树。好友卡继续沿原公开入口读取对应固定版本。
- 新版列表发送 `include_published=1` 时，同一页还可返回以前在该组织内可见且仍有效的已发布合集。历史行以 `entry_kind: "published_snapshot"` 标识，`version` 为正整数，打开卡片及复制均以该固定版本为准。只发布过子目录或部分章节时，兼容读取也限于原快照。实时行携带 `team_shared: true`，可用版本为零，或同时有旧的公开版本号。两种行共用组织、有效成员、成员筛选及翻页约束。实时树已覆盖的历史内容只展示一次，明确关闭的树不从历史兼容入口重现。
- `POST …/project-collections/{id}/team-sharing` 接收 `expected_revision` 与布尔字段 `enabled`。缺省、`null` 或字符串形式的 `enabled` 返回 400，过期修订返回 409。创作者第一次明确关闭共享时会推进 `revision`，包括母合集本身还是草稿、曾单独发布过子目录的情形。用当前修订号重复关闭时保留该修订号。普通草稿保存不会触发显式关闭。成功响应含 `team_shared` 与当前 `revision`。仅创作者可操作一级合集。
- `GET …/project-collections/{id}/team` 每次按当前账号重新校验组织、成员、根目录和实际祖先后返回：

```json
{
  "code": 0,
  "data": {
    "collection_id": "collection-root",
    "title": "住宅案例",
    "item_count": 1,
    "folders": [
      {
        "collection_id": "collection-root",
        "parent_id": "",
        "title": "住宅案例",
        "items": []
      },
      {
        "collection_id": "collection-child",
        "parent_id": "collection-root",
        "title": "现代风格",
        "items": [
          { "content_id": "content-example", "content_version": 2, "title": "客厅", "available": true }
        ]
      },
      { "collection_id": "collection-empty", "parent_id": "collection-child", "title": "空目录", "items": [] }
    ]
  }
}
```

目录按同级保存顺序平铺返回，`parent_id` 表示层级，空目录的 `items` 为 `[]`。`item_count` 按当前可读的笔记 ID 去重。同一篇可从不同目录打开，在母合集只计一次。团队目录只返回阅读所需字段。

作者管理列表和详情中的 `direct_readable_count` 是本层可读篇数，`readable_count` 是含全部下级的可读篇数。两者均在读取时计算，零值会明确返回。`direct_count` 和 `total_count` 保留原归档统计。例如五篇中删去一篇原作后，作者会看到「4篇可读 · 5项归档」，同事目录含四篇。归档时重复放入的多个版本和私有文档也可能使两个数字不同。

### 5.2 正文、版本 0 与媒体

- `GET …/versions/{version}/content` 只接受目录中实际存在的 `(content_id, version)`。正版本必须能解析为作者已发布的固定快照；版本 `0` 表示作者工作台里尚未发布的私有笔记，仅当来源仍可读、归属一致且当前团队授权有效时返回。负数或非数字按 404 处理，不会回退成版本 0。
- 正文按客户阅读接口相同的表示返回，正文先可读；媒体 URL 改写为当前团队上下文路径，客户端不得缓存或复用通用私有存储地址。
- `GET …/versions/{version}/cover` 用团队正文相同的授权读取指定版本。封面优先使用作者设置的图片，其次使用笔记图片或视频帧。成功返回最大 480 × 480 的 JPEG 与 `Cache-Control: private, no-store`，无可用封面时返回 404。草稿版本 0 的封面随当前修订更新，正版本仍按对应发布快照读取。
- `GET` / `HEAD …/media/{media_id}` 每次重新校验根目录、祖先、成员、来源作品和媒体归属。图片支持 `variant=preview`（有界预览）与不带 `variant` 的原图；视频按原文件读取并支持 `Range`。所有响应显式 `Cache-Control: private, no-store`，失败响应同样禁止共享缓存。`HEAD` 只返回头，不读取正文。
- 团队阅读页的图片预览与原图仍使用 30 秒下载预算；视频只在用户点播后以签名 `downloadFile` 下载为本地临时文件再播放，不把可转发的媒体路径交给播放器，并使用与仓库视频传输一致的 15 分钟预算。下载过程通过 `DownloadTask.onProgressUpdate` 展示下载百分比，进度变化时更新界面；关页、失权或切换账号会 abort 并清理临时文件，失败后同一占位块可再次点击重试。
- 私有文档/PDF 不属于团队图文或视频阅读范围，不会出现在团队目录、正文或媒体响应中；原有文档授权入口保持不变。

### 5.3 团队笔记互动

- `GET …/versions/{version}/interactions` 返回点赞、收藏和评论计数、当前账号的点赞与收藏状态，以及评论列表。评论每页默认 20 条，最多 50 条，通过 `next_cursor` 翻页。
- `POST …/interactions/comments` 接受 `text`，去除首尾空白后须为 1 至 500 字。响应与普通笔记的评论结构一致，包含经过筛选的昵称和头像，本人可删除自己的评论。点赞和收藏接收显式布尔字段 `active`，响应包含最终状态与计数，同一账号重复提交同一状态是幂等的。
- 版本 `0` 和固定发布版本使用各自的互动记录。互动属于当前绑定组织与母合集。同一笔记和版本出现在该母合集的多个子目录时共用互动，读取和写入仍逐次核对当前路径。团队记录仅在团队入口读取，公开笔记的互动独立保存。解绑或转到其他组织后重新共享时，新的组织访问自己的互动记录。
- 所有互动入口都经过现有工作台签名和团队授权，所有成功与业务错误响应使用 `Cache-Control: private, no-store`。互动写入和授权校验在同一事务内完成，无需数据库迁移。

### 5.4 失败、复制与回滚

- 关闭根共享、根被移成子目录或成员资格失效后，原根的目录、正文和媒体入口都会复核权限。只移走子目录时，它在旧根下的路径失效，其余目录照常可读。
- 原笔记被删除时只移除该笔记的阅读入口。正文不可读时隐藏当前笔记，返回时重新读取团队目录。素材返回 404/410 时重新核对该篇的可读性，笔记仍可读时只标记素材，其余笔记继续按目录权限读取。服务暂时故障会显示重试提示。团队阅读不会写入客户访问或通知，作者关闭团队共享仍可分别管理历史公开卡片。
- `POST …/project-collections/{id}/team/copy` 接受 `owner_id` 与 `idempotency_key`。可见的主合集、子合集、孙合集及空分类分别生成独立的草稿 ID，保留原有同级顺序和分类内的作品顺序。已撤回或已删除的目录及其下级不进入副本。团队共享开关、协作者、分享记录、原稿和媒体不随复制转移。
- 每个分类只取同一作品首个仍可转存的固定公开版本。相同作品出现在多个分类时，各分类都保留它。笔记草稿、私有文档和失效来源跳过。有子目录但没有可复制作品时保留目录结构。单个空根目录且无可复制作品时返回 409。整棵团队目录按作品 ID 去重后超过 500 篇时返回 400，不截断或写入部分副本。
- [已发版本复制](project-collection-copy.md)只使用所选版本，未发布或已撤回的章节不会随同复制。新整册在私有 `chapter_sources` 中记录共同入选的父子章节关系。旧快照缺少父级信息，或父级未入选、已不可见时，可见章节直接挂到新主合集下。公开阅读接口和作品位置保持不变。
- 两个接口均在同一事务内写入整棵目录、重试记录和审计记录。相同请求重试返回同一份主合集，同一标识配不同参数返回 409。响应的 `items` 和 `direct_count` 仅含本级作品，`child_count` 为直属子合集数，`total_count` 为整棵目录的去重作品数。小程序拿到带子目录的副本后，重新读取完整分页列表和主合集详情，打开分类管理页。读取失败时只重试刷新。
- 回退客户端和服务端无需数据库迁移。旧版本忽略团队字段，团队专用路径在旧服务上返回 404。代码回退会保留原存储中的共享选择。如需今后再启用新版本时仍保持关闭，可先用当前修订号显式关闭对应开关。已创建的独立草稿和原有好友卡片按各自生命周期管理。

## 6. C07 分享归因与统计

- 合集分享沿用现有分享接口：`route_key=pages/collectionreader/collectionreader`，`content_id` 和 `content_version` 分别放合集 ID 与版本。
- 目录 Enter 沿用合集 route/content/version。进入固定子作品时，EntryInput 在真实子作品 route/content/version 之外追加 `collection_id`、`collection_version`，并继续使用原合集 `share_token`。
- 服务端只有在分享目标为该合集、不可变清单确实包含该子版本、合集和源作品当前均可访问时，才把实际分享人 B 的 `share_id` 继承到子作品 Entry。客户端声明但无效的合集上下文直接拒绝，不降级为普通直访采集。
- Entry 持久化合集上下文；事件、通知投递前资格复核都会重新检查。合集撤回或源作品失效后，旧 Entry 不能继续产生有效事件或提醒。
- `MyShares.page_views` 保持历史兼容的总 page view，另返回 `directory_views` 和 `content_views`，避免把打开目录误写成全文阅读。
- 浏览提醒收件人仍是实际小程序分享人 B；`collection_directory_browse` 表示打开合集，`collection_content_browse` 表示查看合集中的作品。
- 公开 GET 只读取，不创建 Entry、事件或提醒。所有采集仍受全局 consent 版本约束。

## 7. 客户端与网页

- 原生工作台从“项目合集”进入管理；合集阅读页提供好友分享和复制网页链接。内部打开作品只传递已验证的原分享 token，不新建读者分享。
- 团队目录复用小程序统一导航栏，并为可见笔记加载封面。点击笔记后，由 `pages/contentreader/contentreader` 按团队母合集、所属目录和笔记版本读取和展示原生图文或视频。目录与阅读页均使用私有工作台守卫。封面、预览、原图和视频由 `utils/project-collections-api` 签名下载为本地临时文件。返回目录时重新核对可读性。团队笔记直接复用普通笔记的评论区、点赞、收藏和微信原生分享按钮。分享卡只携带团队合集、目录、笔记和版本的定位参数，并使用通用标题及封面。接收方仍需登录，服务端重新校验团队阅读权限。
- 合集目录封面和子作品内部媒体均使用合集范围内的鉴权地址；原作品撤回后，目录中的标题和封面不再展示。
- `/share/s/:code` 展示目录，`/share/s/:code/items/:position` 展示固定子作品。网页 GET、封面预取不会生成阅读记录。
- 网页进入小程序只有在来源 Entry、已确认 page_view 和最终原生目标完全一致时才返回 `handoff_ready=true`。目录来源不能给子作品目标签发相同证明。
- SDK 在身份切换、撤回分析同意或访问过期时清除原分享归因；普通重试不会恢复已经清除的 token。

## 8. 范围限制
- 跨企业或跨归属授权平台。一个合集只有一个现有 `owner_id`。
- 私密项目资料包；它使用项目成员及接收人权限，不与公开合集共用“公开/私密”开关。

## 9. 编辑合集时处理失效作品

### 管理读取

`GET /workbench/project-collections/{id}` 在既有创建者、归属和管理权限校验后，重新批量检查每个固定来源。失效条目保留该合集已保存的 `content_id`、版本和原位置，返回 `available: false` 并去除失效封面。已发布作品保留合集保存的标题，失效私有文档显示「文档已不可用」。有效条目返回 `available: true`。这只是当前管理视图，不写回合集、不增加 `revision`，也不改变历史发布清单。

公开读取继续使用原有脱敏规则：失效条目只保留不可用占位，不返回原标题、内容 ID、版本或封面。普通合集分页列表不承担逐个合集的来源可用性检查；客户端应以管理详情及最终保存校验为准，不能根据候选列表当前一页是否包含某作品来推断失效。

### 保存、预览与发布错误

三个操作都复用服务端最终来源校验。已删除、撤回或不在授权范围的来源仍返回 HTTP 404；仅此类来源校验错误增加以下结构，不改变鉴权、修订冲突、参数错误或服务故障的处理：

```json
{
  "code": 404,
  "msg": "合集中有 1 个作品已不可访问，请移除失效作品后重试",
  "data": {
    "reason": "project_collection_sources_unavailable",
    "unavailable_items": [
      { "content_id": "content-example", "content_version": 1 }
    ]
  }
}
```

客户端以 `data.reason` 识别此错误，按 `(content_id, content_version)` 标记仍在当前草稿中的对应作品；不靠提示文字匹配、不自动更新固定来源版本、不覆盖用户在请求期间输入的标题或简介。错误数据只包含请求或该已授权合集中的来源标识，不查询或返回其他归属的标题。数据库读取失败仍为服务错误，不可伪装为作品失效。

### 自动清理与继续操作

保存草稿、共享预览、重命名或移动合集时，小程序先从当前操作中移除管理详情标记为 `available: false` 的条目。若操作期间又有作品失效，小程序按服务端返回的作品 ID 和固定版本清理，并对同一份草稿重试一次。保存采用 `expected_revision`，保留有效作品的顺序及仍有效的封面。编辑期间的新输入留在草稿中。

发布确认时若作品失效，小程序生成更新后的预览，由发布人确认实际共享的内容。全部作品失效时仍可保存空草稿，添加可公开作品后即可共享。已发布合集的访客可继续浏览其中的有效作品。

“我的合集”支持三级目录。长按文件夹可调整同级顺序或移入目标目录，也可从“移动到”选择目标。移动会带上整个子树，目标须属于同一账号及归属，移动后最多三级。详情中的作品可拖入当前目录的直属子文件夹。
