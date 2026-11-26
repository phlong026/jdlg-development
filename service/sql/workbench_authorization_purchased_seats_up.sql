-- Apply to the existing organization schema before activating the new API.
ALTER TABLE workbench_organizations
  ADD COLUMN purchased_seats INT UNSIGNED NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS workbench_organization_seat_changes (
  id BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  organization_id BIGINT UNSIGNED NOT NULL,
  previous_purchased_seats INT UNSIGNED NOT NULL,
  purchased_seats INT UNSIGNED NOT NULL,
  operator_user_id BIGINT UNSIGNED NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  INDEX idx_workbench_seat_change_org (organization_id,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
