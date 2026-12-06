package erpdb

import (
	"context"

	"github.com/Karthikeyan49/Framwork/internal/platform/postgres"
	"github.com/Karthikeyan49/Framwork/internal/tenant"
)

// BatchMastersChanged checks the last revision written for every touched master
// before any mirror sees the live configuration. The later CAS writes also
// catch masters that change outside the reversal's repeatable-read snapshot.
func BatchMastersChanged(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (bool, error) {
	var changed bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM (
  SELECT DISTINCT ON (kind,master_code) kind,master_code,master_revision
  FROM runtime.command_batch_steps WHERE tenant_id=$1 AND batch_id=$2 AND master_code IS NOT NULL
  ORDER BY kind,master_code,step_no DESC
 ) s
 LEFT JOIN runtime.erp_accounts a ON s.kind='account' AND a.tenant_id=$1 AND a.account_code=s.master_code
 LEFT JOIN runtime.erp_items i ON s.kind='item' AND i.tenant_id=$1 AND i.item_code=s.master_code
 LEFT JOIN runtime.erp_locations l ON s.kind='location' AND l.tenant_id=$1 AND l.location_code=s.master_code
 WHERE s.master_revision IS DISTINCT FROM COALESCE(a.revision,i.revision,l.revision)
 )`, a.TenantID(), id).Scan(&changed)
	return changed, err
}

// BatchIrreversibleMasterStep refuses a combination that the ordinary ERP
// guards would prevent us from undoing even immediately after submission.
// Journal/stock mirrors and deactivated child accounts leave history behind.
func BatchIrreversibleMasterStep(ctx context.Context, q postgres.Executor, a tenant.Access, id string) (int, error) {
	var step int
	err := q.QueryRowContext(ctx, `WITH masters AS MATERIALIZED (
 SELECT kind,master_code,master_revision,step_no,undo FROM runtime.command_batch_steps
 WHERE tenant_id=$1 AND batch_id=$2 AND master_code IS NOT NULL
 )
 SELECT COALESCE(min(step_no),0) FROM (
  SELECT s.step_no FROM masters s
  WHERE CASE WHEN s.kind='account' AND s.undo @> '{"require_unused":true}' THEN EXISTS (
    SELECT 1 FROM runtime.erp_journal_lines l WHERE l.tenant_id=$1 AND l.account_code=s.master_code
   ) ELSE false END
  OR CASE WHEN s.kind='account' AND s.undo @> '{"require_no_children":true}' THEN EXISTS (
    SELECT 1 FROM runtime.erp_accounts a WHERE a.tenant_id=$1 AND a.parent_code=s.master_code
   ) ELSE false END
  OR CASE WHEN s.kind='item' AND s.undo @> '{"require_unused":true}' THEN EXISTS (
    SELECT 1 FROM runtime.erp_stock_entries e WHERE e.tenant_id=$1 AND e.item_code=s.master_code
   ) ELSE false END
  UNION ALL
  SELECT min(step_no) FROM masters GROUP BY kind,master_code HAVING max(master_revision)+count(*)>1000000
 ) blocked`, a.TenantID(), id).Scan(&step)
	return step, err
}
