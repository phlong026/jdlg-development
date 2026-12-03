# 手机号身份一致性约定

## 权威与兼容边界

- 短信登录只认 `user_identities(identity_type='phone')` 中已验证身份，并在事务内解析最多 5 级 `merged_source`。`user_profiles.phone` 和历史 `phone_<号码>` 用户名不能单独证明账号归属。
- 已登录用户通过 `/phone/bind` 明确绑定时，手机号身份与有效账号资料在同一事务内更新；其他有效账号占用时保持 `40901`，不按昵称或资料自动合并。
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
```

对账结果还需结合 `users.user_type='miniprogram'`、`merge_status='merged_source'` 与 `merged_to_user_id` 的实际链路判断有效账号。上线动作不包含自动清洗历史数据。
