# 模板广场首屏和卡片分页

客户端请求 `GET /api/v1/miniprogram/templates/tab-config?first_cards=1` 时，若没有传 `parent`，且存在标签和值都非空的主分类，原响应的 `data` 会附带该分类第一页的 `first_cards`。首批固定为 12 张，不接受请求里的页号、筛选、关键词和快照覆盖。旧客户端、不传此参数或传入任何 `parent` 的请求保留原有分类结构。没有合法主分类时不发起列表查询。

## 接口约定

分类响应声明 `square_exact: true` 后，列表和检索可使用冻结排序。普通分页和搜索各自从第一页开始。下面的 `<snapshot_id>` 取自本次检索的首屏，使用十进制字符串原样传递。

```http
GET /api/v1/miniprogram/templates?view=cards&square_exact=1&main_tab=home&page=1&page_size=12
GET /api/v1/miniprogram/templates/search?view=cards&square_exact=1&main_tab=scene&sub_tab=villa&third_tab=modern&keyword=外观&page=1&page_size=12
GET /api/v1/miniprogram/templates/search?view=cards&square_exact=1&main_tab=scene&sub_tab=villa&third_tab=modern&keyword=外观&page=2&page_size=12&snapshot_id=<snapshot_id>
```

- `data` 含 `view`、`list`、`total`、`page`、`page_size`。冻结分页增加 `snapshot_id` 和 `has_more`。分类接口内的首批卡片另带 `main_tab`，下一页携带相同筛选和快照请求第 2 页。空结果可返回字符串 `"0"`。
- 列表按点赞数降序，检索按下载数降序，同分时按创建时间和 ID 降序。点赞、下载与新增作品不重排已有快照。撤回作品留空位，实时总数可减少，应按 `has_more` 判断是否继续。筛选和页大小变化时从第一页重新申请快照。
- 卡片包含 `id`、`name`、`category`、三级标签、`thumbnail`、`image_width`、`image_height`，以及有已发布预算时的 `budget_reference`。仅当卡片允许公开且已通过预览图校验时显示收费作品图片。公开封面优先使用已有缩略图。旧版本站公开封面可按 480 像素宽缩放，外站与带签名的公开 URL 保持原样。
- 不带 `view=cards` 继续使用完整列表及原有作者信息。单独传 `view=cards` 时使用精确子分类筛选，兼容未使用快照的调用，跨页顺序可随互动变化。只查父级「全部」时仍包含未填子级的历史作品。

## 失败、降级与回退

- 普通列表缺少分类或续页标识、标识格式非法返回 400。已过期的快照返回 409，客户端重新载入。超过既有容量限制返回 503。其它续页错误保留已有列表和原续页标识用于重试。
- 首批读取失败时保留分类，`first_cards_error` 为 503 或 500，等待用户重试。旧服务未内嵌首批卡片时，客户端可另查列表。关闭首批合并只需停止发送 `first_cards=1`。
- 旧入口 `/api/v1/miniprogram/templates/favorites` 逐页核对当前作者、免费和付费授权。变更作者不会向原作者转让购买权益。调用者仍可读取已购买的模板。已失效引用保留总数，列表不返回对应作品。模板或必要的授权读取失败返回 500。
- 本批不改表。可先回退客户端并保留对旧接口的兼容。若只需要停用卡片，客户端移除 `view=cards` 和 `first_cards=1` 即可，保留精确分页和旧收藏的权限修复。

## 本地复核

四个测试环境变量 `TEMPLATE_BUDGET_MYSQL_TEST_DSN`、`JDLG_TEMPLATE_TEST_MYSQL_DSN`、`JDLG_TEST_MYSQL_DSN` 和 `MEMBERSHIP_MYSQL_TEST_DSN` 必须指向可销毁的本机测试服务。检查输出没有跳过项。

```sh
cd service
go test -mod=readonly -race -count=1 -v ./route -run '^Test(TemplateFirstCards|CompactSquare|SquareExact|TemplateCardsExact|TemplatePageMySQL|TA2LegacyFavorite|TemplateMembershipDownloadHTTP)'
bash scripts/test-template-update.sh
cd ../miniprogram
node --test tests/template-square-entry.test.js tests/public-browse-prefetch.test.js tests/tab-scroll-recovery.test.js
```
