-- Existing deployments can add this nullable column before switching binaries.
-- Check information_schema.columns first if the new service has already started.
ALTER TABLE templates
    ADD COLUMN make_same_prompt LONGTEXT NULL COMMENT '做同款运营覆盖提示词（不对前端公开）';
