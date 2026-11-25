-- Read-only inventory. This script never grants or revokes any account.
-- Run after the existing users/certification/tracking schemas are initialized.
-- In THIS database session, first set @workbench_candidate_tenant to the exact
-- TRACKING_TENANT used by this deployment. Missing/blank tenant returns no rows.
-- Example syntax only: SET @workbench_candidate_tenant = 'your-actual-tenant';
-- Review real institution membership manually; at most 10 enabled accounts each.
-- can_withdraw and a self-reported identity are deliberately not grant evidence.

SELECT
    u.id AS user_id,
    u.username,
    @workbench_candidate_tenant AS checked_tracking_tenant,
    EXISTS (
        SELECT 1 FROM certification_applications c
        WHERE c.user_id = u.id
          AND c.type = 'designer' AND c.status = 'approved'
          AND TRIM(c.identity_type) = '设计师'
    ) AS approved_designer,
    EXISTS (
        SELECT 1 FROM tracking_access t
        WHERE t.user_id = u.id AND t.tenant_id = @workbench_candidate_tenant
          AND t.enabled = TRUE AND t.can_manage = TRUE
    ) AS explicit_workbench_management,
    EXISTS (
        SELECT 1 FROM tracking_access t
        WHERE t.user_id = u.id AND t.tenant_id = @workbench_candidate_tenant
          AND t.enabled = TRUE AND t.can_view = TRUE
    ) AS explicit_tracking_view
FROM users u
WHERE NULLIF(TRIM(@workbench_candidate_tenant), '') IS NOT NULL
  AND u.user_type = 'miniprogram'
  AND COALESCE(u.status, 'active') = 'active'
  AND COALESCE(u.merge_status, 'normal') <> 'merged_source'
  AND (
      EXISTS (
          SELECT 1 FROM certification_applications c
          WHERE c.user_id = u.id
            AND c.type = 'designer' AND c.status = 'approved'
            AND TRIM(c.identity_type) = '设计师'
      )
      OR EXISTS (
          SELECT 1 FROM tracking_access t
          WHERE t.user_id = u.id AND t.tenant_id = @workbench_candidate_tenant
            AND t.enabled = TRUE AND (t.can_manage = TRUE OR t.can_view = TRUE)
      )
  )
ORDER BY u.id;
