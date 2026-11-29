# 复制公开合集

`POST /api/v1/miniprogram/workbench/project-collections/{id}/versions/{version}/copy` 接受 `owner_id` 和 `idempotency_key`，返回新建的合集草稿。目标归属必须属于当前签名账号的数据范围。请求重试使用同一个幂等键。

草稿采用独立的合集 ID，仅引用该公开版本仍可访问的固定作品版本。原笔记、媒体、原作者和原合集不变。作品的公开资格在读、保存和发布时重新检查。私有资料、失效作品及原分享凭证不进入副本。

副本发布后，按自己的合集 ID 和版本创建链接，由现有分享接口记录发起分享的账号。
