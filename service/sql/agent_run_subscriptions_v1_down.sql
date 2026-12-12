-- Optional destructive rollback. Stop workers and back up subscription receipts first.
DROP TABLE IF EXISTS agent_run_subscriptions;
