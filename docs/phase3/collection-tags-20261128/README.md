# 三级合集与笔记标签

更新于 2026-12-03。本文说明内容工作台的整理和查询接口。

## 行为与验收边界

- 以完整笔记为单位。合集支持主合集、子合集和第三级子合集，支持名称搜索、直接新建、重命名。多归属沿用既有内容归属选择。
- 管理视图汇总本级及所有下级合集，按 `content_id` 去重；可切换全部、本级、子合集并按标题搜索。
- 笔记列表常驻“加入合集”“移出合集”两个悬浮入口，先选笔记再选目录。已复制的作品可以从同一账号有权管理的其他归属目录移出，选择器会展示完整路径。新增归类须选择与作品同归属的目录。移出操作只解除所选目录中的关联。
- 单篇可加入多个主、子合集；选择过程中可新建，原勾选保留。展开与勾选分别操作。最近使用显示完整路径。
- “管理”进入批量整理；添加／移除标签仅增减所选关系，保留其他标签。标签管理支持新建、改名、删除。
- “未入合集”列出尚未归入该作者任一可编辑合集的作品。作品只出现在已撤回合集时也符合条件。工作台先按归属、类型、标题、合集和标签筛选，再排序、分页。
- 管理层级与公开清单分开。界面使用“预览发布本级”，只发布本级已发布作品的固定版本；版本0私有草稿不公开。整理不自动改动历史公开清单。

## 接口

前缀 `/api/v1/miniprogram/workbench`。全部复用工作台功能开关、账号和内容归属授权。

合集输入新增 `parent_id`。PATCH 省略时保持原父级，显式空串移动到根。根合集的创建重试沿用旧幂等标识。父子必须属于同一账号和归属，最多三级。移动目录时要同时容纳它的整个子树，目标不能位于自己的下级。删除有子合集的目录前须先移出子合集，解散会将直属子合集提升一级。

合集管理返回 `parent_id`、本级条目数 `direct_count`、直属文件夹数 `child_count` 和含全部下级的去重作品数 `total_count`。详情的 `aggregate_items` 按作品去重，`items` 是直接归入本级的固定版本。

`GET /contents?unassigned_only=true` 查询未入合集作品，可叠加 `tag_id` 和原有类型、标题、归属与排序。返回 `unassigned_only: true`、选用的 `tag_id` 以及筛选结果自身的 `next_cursor`。可编辑合集或标签关系发生变化时，过期游标返回 409，客户端重新读取符合条件的第一页。

`POST /project-collections/organize`：

```json
{"items":[{"content_id":"opaque-content-id","content_version":2}],"changes":[{"collection_id":"opaque-collection-id","expected_revision":3,"operation":"add"}]}
```

`operation` 为 `add/remove`。最多 100 篇、20 个合集，单合集最多 500 篇。全部校验通过后在同一事务写入，任一失败整体回滚，返回 `{collections,affected_count}`。已有单一版本的笔记可通过 `add` 原位更新版本。已有多个固定版本的历史笔记允许继续保存、预览和发布原有版本，加入新版本前须在合集编辑页移出多余的版本。`remove` 按笔记 ID 移出其全部版本。

普通草稿通过整理接口以版本0加入，原正文不复制；合集后续可保存这些已有草稿。旧完整保存入口仍只允许新加入已发布作品与原有私有文档类型。

| 方法 | 路径 | 输入／输出 |
| --- | --- | --- |
| GET | `/content-tags` | `{items:[{tag_id,name,revision}],max_tags:100}` |
| POST | `/content-tags` | `{name,idempotency_key}` → tag |
| PATCH | `/content-tags/:id` | `{name,expected_revision}` → tag |
| DELETE | `/content-tags/:id` | `{expected_revision}` → 删除状态 |
| POST | `/content-tags/assignments` | `{content_ids:[...]}` → `{items:[{content_id,tag_ids:[]}]}` |
| POST | `/content-tags/batch` | `{content_ids,tag_ids,operation:"add"}` → 更新后关联 |

批量标签支持add/remove。每账号最多100个有效标签，名称1至20字，每篇最多20标签，每批最多100篇和20标签。标签内部按账号隔离；服务端校验内容授权，不相信客户端owner。删除标签不删除笔记。

## 持久化与回退

复用tracking records，无新增依赖或SQL schema迁移。合集记录用已有session索引记录父级，旧空值记录仍为根合集。列表保持数据库keyset分页，子计数用轻量投影，避免全账号完整payload扫描。

匹配的前后端应一起发布、一起回退。回退保留整理记录、笔记和媒体；旧版不显示层级和标签。含普通版本0草稿的合集在旧版编辑前需先移出这些引用，原笔记保留。

## 验证

后端：`CGO_ENABLED=0 go test ./tracking ./route -count=1`、`CGO_ENABLED=0 go vet ./tracking ./route`、`CGO_ENABLED=0 go build ./...`。本机CGO版route测试会在既有go-m1cpu初始化崩溃，关闭CGO使用现有替代路径。

前端：配置 `REPORT_TEST_NODE_MODULES` 指向既有TypeScript运行时，执行 `node --test tests/*.test.js`、`npm run typecheck`；共享组件及页面通过已安装微信wcc原生编译。完整检查结果见同目录验证记录。

覆盖层级／权限拒绝、幂等父级、跨版本去重、原子回滚、草稿隔离、移出不删正文、标签混合关系、功能开关、分页异常、后台创建恢复、账号切换迟到回包及TS/JS同步。真机视觉、触摸、上传、部署尚未验证。
