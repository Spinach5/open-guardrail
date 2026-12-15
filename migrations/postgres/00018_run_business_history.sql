-- +goose Up
-- No automatic rollback: multiple Runs may now share a business ID.
-- Check for duplicates before restoring the unique index.
CREATE INDEX guardrail_run_business_history ON guardrail_run(workspace_id, project_id, scene_key, business_id);
DROP INDEX uk_guardrail_run_business_id;
