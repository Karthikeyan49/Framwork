# Atomic create and workflow approval in HTTP V1

In the enabled preview runtime, send `POST` with `Content-Type: application/json`
to either entity commands endpoint.

```text
/v1/tenants/{tenant}/preview/{app}/versions/{revision}/entities/{entity}/commands
/v1/tenants/{tenant}/preview/{app}/datasets/{dataset}/bindings/{binding}/entities/{entity}/commands
```

```json
{
  "operation": "create_and_start",
  "command_key": "8e551399-54c2-46c9-9bb9-b5f30e48102a",
  "workflow_id": "workflow.purchase_request.review",
  "values": {"field.purchase_request.status": "submitted"}
}
```

The key is required and belongs to the authenticated actor within the tenant and
application. Create accepts the entity's normal field values. The server assigns
the record ID and uses it to start the named workflow. The workflow must belong to
that entity and declare `start_on: "create"` in application schema `1.6.0`. Such
workflows use this entry point exclusively. Other record-created triggers still run
under their existing rules. Missing or ineligible workflows produce `400
invalid_workflow_input`. Live authorization and write entitlement can produce
HTTP 403. Any failed start rolls back the create.

HTTP 200 returns the normal create response plus `workflow_instance_id`. A replay
returns the original record ID, creation version and workflow instance ID, with
`replayed: true` and empty `values`. Different input under the same key returns
`409 command_conflict`. After an uncertain response, use the same actor and
`GET /v1/tenants/{tenant}/preview/{app}/commands/{command_key}`. A committed receipt
includes `operation: "create_and_start"`, `record_id`, `record_version` and
`workflow_instance_id`. `UNKNOWN` has the existing reconciliation semantics.

## Authoring an approval outcome

For an application document on `1.6.0`, use authoring workflow DSL `2.1.0` with
the following optional properties on a workflow and its approval state.

```yaml
# Workflow properties
entity_ref: entity.purchase_request
trigger: manual
start_on: create

# Approval state property
outcomes:
  approved:
    set:
      field.purchase_request.status: {source: literal, value: approved}
      field.purchase_request.decided_by: {source: approver}
      field.purchase_request.decided_at: {source: decision_time}
  rejected:
    set:
      field.purchase_request.status: {source: literal, value: rejected}
```

`approver` writes the deciding member's user ID into a string field.
`decision_time` writes the UTC time sampled once from PostgreSQL for that signal
into a datetime field. Literals use the field's normal wire format, including
explicit `null` for optional fields. Each branch may assign up to 32 custom
fields of the workflow's entity. The workflow pins the outcome and transitions
in its immutable plan. Omitted branches have no record effect.
Branches with a record effect cannot lead to approval-gated tools.

Use the existing workflow instance signal endpoint and `approve` or `reject`
with the expected workflow `version`, `state_id` and signal idempotency key.
The outcome also checks the record version captured at start, advanced only by
earlier outcome writes from this instance. An intervening record edit makes the
decision stale. A patch and its `record.updated` evidence commit together with
the signal receipt, workflow history, and lifecycle evidence. The pinned plan
controls workflow branching after the outcome. A field or row
denial returns `403 workflow_outcome_failed`, a stale record or binding returns
`409 workflow_outcome_failed`, and invalid business values return `422
workflow_outcome_failed`. These failures leave the approval pending and record
a denied `workflows.outcome_failed` audit entry with the workflow and branch.
An entitlement refusal returns its existing `403 entitlement_write_denied`.
For an uncertain signal result, use the workflow instance endpoint and the
original signal key to reconcile before attempting a different decision.
