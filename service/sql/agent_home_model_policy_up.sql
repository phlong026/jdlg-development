-- Manual, retryable migration. The migration runner holds the Agent schema lock.
SET @home_policy_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_model_catalog' AND column_name='reasoning_efforts_json'), 'ALTER TABLE agent_model_catalog ADD COLUMN reasoning_efforts_json VARCHAR(128) NULL', 'DO 0');
PREPARE home_policy_change FROM @home_policy_ddl;
EXECUTE home_policy_change;
DEALLOCATE PREPARE home_policy_change;
SET @home_policy_ddl = IF(NOT EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_model_catalog' AND column_name='reasoning_effort'), 'ALTER TABLE agent_model_catalog ADD COLUMN reasoning_effort VARCHAR(16) NOT NULL DEFAULT ''''', 'DO 0');
PREPARE home_policy_change FROM @home_policy_ddl;
EXECUTE home_policy_change;
DEALLOCATE PREPARE home_policy_change;
