# 手机号身份一致性约定

## 权威与兼容边界

- 短信登录只认 `user_identities(identity_type='phone')` 中 `verified_at IS NOT NULL` 的身份，并在事务内解析最多 5 级 `merged_source`。`user_profiles.phone`、历史 `phone_<号码>` 用户名和 `verified_at IS NULL` 的占位身份都不能单独证明账号归属。
- 未验证占位不会登录其记录账号，也不会创建第二个身份。用户需先从原账号或其他已验证登录方式进入，再通过 `/phone/bind` 明确验证绑定；其他有效账号尝试绑定仍按冲突拒绝。环状、断链或超过 5 级的合并关系显式失败并转人工，不猜测有效账号。
- 已登录用户通过 `/phone/bind` 明确绑定时，手机号身份与有效账号资料在同一事务内更新；同时退休该有效账号及最多 5 级合并来源上的其他已验证手机号。其他有效账号占用时保持 `40901`，不按昵称或资料自动合并。
- 已验证手机号仍挂在 `merged_source` 时，短信登录会先锁完整合并链，再锁手机号身份。仅当有效账号没有已验证手机号时，来源凭据才可迁入；有效账号已有另一已验证号码时，登录与注册路径都返回安全冲突，不能凭旧来源验证码挤掉现用号码。
- 显式换绑退休的号码不再指向原账号。号码后来由独立用户真实持有并完成短信验证时，按首次注册创建独立账号，不能回到旧号所属账号。
- 号码没有身份行、却已经挂在某个有效账号上（资料里留着这个号码，或老账号直接拿 `phone_<号码>` 当用户名）时，短信注册返回 `40906` 并拒绝：资料手机号没经过短信验证，不能凭一条验证码把它认领走；也不能另起一个空账号，否则用户「登录成功」却进了一个空号。原账号需先用其他方式登录，再通过 `/phone/bind` 完成验证。已被合并走的 `merged_source` 旧账号不在此列，它们资料里留下的号码按上一条视为已经退下来。
- 绑定与短信登录对同一个号码加锁顺序一致：先锁账号行，再锁身份行。
- 模板下载现有兼容资格仍读取当前账号 `user_profiles.phone`；下载专用微信手机号授权不得自动生成短信登录身份。
- 绑定号码发生变化时，旧的账号手机号业务联系同意会撤回并递增 revision。`user_provided` 线索保留，`account_bound` 与 `online_only` 按既有可见性规则处理；新号码需要重新明确同意。

## 部署前只读对账

上线前需要在目标库执行只读对账并人工处理结果；不得用姓名、昵称或仅资料手机号自动归并账号。

```sql
-- 仅资料手机号：保留既有下载兼容资格，但不能用于短信登录。
SELECT p.user_id,
       CONCAT(LEFT(p.phone, 3), '****', RIGHT(p.phone, 4)) AS phone_masked
FROM user_profiles p
LEFT JOIN user_identities i
  ON i.identity_type = 'phone' AND i.identity_key = p.phone
WHERE COALESCE(p.phone, '') <> '' AND i.id IS NULL;

-- 挂在有效账号上却没有任何身份行的号码（资料手机号或历史 phone_ 用户名）：
-- 部署后用该号码做短信注册会被 40906 拒绝，上线前应逐个确认归属。
-- 2026-12-07 在生产库执行结果为 0 行。
SELECT u.id AS user_id, 'profile_phone' AS source
FROM user_profiles p
JOIN users u ON u.id = p.user_id
WHERE COALESCE(u.merge_status, 'normal') <> 'merged_source' AND COALESCE(p.phone, '') <> ''
  AND NOT EXISTS (SELECT 1 FROM user_identities i WHERE i.identity_type = 'phone' AND i.identity_key = p.phone)
UNION ALL
SELECT u.id, 'legacy_username'
FROM users u
WHERE u.user_type = 'miniprogram' AND COALESCE(u.merge_status, 'normal') <> 'merged_source'
  AND u.username REGEXP '^phone_1[0-9]{10}$'
  AND NOT EXISTS (SELECT 1 FROM user_identities i WHERE i.identity_type = 'phone' AND i.identity_key = SUBSTRING(u.username, 7));

-- 同号码的资料账号与已验证身份账号不同：必须人工确认，不自动认领。
SELECT p.user_id AS profile_user_id,
       i.user_id AS identity_user_id,
       CONCAT(LEFT(p.phone, 3), '****', RIGHT(p.phone, 4)) AS phone_masked
FROM user_profiles p
JOIN user_identities i
  ON i.identity_type = 'phone' AND i.identity_key = p.phone
WHERE p.user_id <> i.user_id;

-- 已验证身份与其账号资料不一致或缺失：部署后首次登录会事务性修正资料并撤回旧联系同意。
SELECT i.user_id,
       CONCAT(LEFT(i.identity_key, 3), '****', RIGHT(i.identity_key, 4)) AS identity_phone_masked,
       CASE WHEN p.user_id IS NULL THEN 'missing_profile' ELSE 'phone_mismatch' END AS mismatch
FROM user_identities i
LEFT JOIN user_profiles p ON p.user_id = i.user_id
WHERE i.identity_type = 'phone'
  AND (p.user_id IS NULL OR COALESCE(p.phone, '') <> i.identity_key);

-- 未验证占位：不能用于短信登录；逐项确认应由哪个已登录账号执行显式绑定。
SELECT i.user_id,
       CONCAT(LEFT(i.identity_key, 3), '****', RIGHT(i.identity_key, 4)) AS phone_masked,
       i.created_at
FROM user_identities i
WHERE i.identity_type = 'phone' AND i.verified_at IS NULL;

-- 同一有效账号可达的多个 verified 手机号：来源登录不会覆盖有效账号现用号码，
-- 上线前仍应核对真实归属，必要时由已登录有效账号显式选择并换绑。
SELECT COALESCE(u.merged_to_user_id, u.id) AS immediate_target_user_id,
       COUNT(*) AS verified_phone_count
FROM user_identities i
JOIN users u ON u.id = i.user_id
WHERE i.identity_type = 'phone' AND i.verified_at IS NOT NULL
GROUP BY COALESCE(u.merged_to_user_id, u.id)
HAVING COUNT(*) > 1;
```

最后一个查询只按一跳聚合，用于发现候选，不替代逐级链路核对。对账结果还需结合 `users.user_type='miniprogram'`、`merge_status='merged_source'` 与 `merged_to_user_id` 的实际链路判断有效账号。上线动作不包含按个人资料自动认领或清洗历史数据，也不改变仅存在于 profile 的历史下载兼容资格和企业下载授权。
