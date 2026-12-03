-- +goose Up
ALTER TABLE runtime.command_receipts ADD COLUMN workflow_instance_id uuid;
ALTER TABLE runtime.command_receipts DROP CONSTRAINT command_receipts_operation_check;
ALTER TABLE runtime.command_receipts ADD CONSTRAINT command_receipts_operation_check CHECK (
 (operation IN ('create','update','delete','patch') AND workflow_instance_id IS NULL)
 OR (operation = 'create_and_start' AND workflow_instance_id IS NOT NULL)
);
ALTER TABLE runtime.command_receipts ADD CONSTRAINT command_receipts_workflow_instance_fk
 FOREIGN KEY (tenant_id,workflow_instance_id) REFERENCES runtime.workflow_instances(tenant_id,id);
GRANT INSERT(workflow_instance_id) ON runtime.command_receipts TO framework_app;

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN RAISE EXCEPTION 'retain atomic workflow approval receipts; reviewed forward recovery only'; END $$;
-- +goose StatementEnd
