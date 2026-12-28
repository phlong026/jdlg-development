-- Manual, retryable migration. The migration runner holds the Agent schema lock.
SET @home_policy_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_model_catalog' AND column_name='reasoning_efforts_json'), 'ALTER TABLE agent_model_catalog DROP COLUMN reasoning_efforts_json', 'DO 0');
PREPARE home_policy_change FROM @home_policy_ddl;
EXECUTE home_policy_change;
DEALLOCATE PREPARE home_policy_change;
SET @home_policy_ddl = IF(EXISTS(SELECT 1 FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='agent_model_catalog' AND column_name='reasoning_effort'), 'ALTER TABLE agent_model_catalog DROP COLUMN reasoning_effort', 'DO 0');
PREPARE home_policy_change FROM @home_policy_ddl;
EXECUTE home_policy_change;
DEALLOCATE PREPARE home_policy_change;
