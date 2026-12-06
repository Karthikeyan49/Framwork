# Command batches

Enable `COMMAND_BATCHES_ENABLED=true` on the development/test preview API
after applying migration 00104. In production, enable it with the
[hosted workspace profile](../operations/HOSTED_WORKSPACES.md) and apply all
migrations before startup. The paths and request contract are the same. A
hosted batch changes live workspace data. Access uses the usual bearer token,
live workspace membership and application policy. Configure
`COMMAND_BATCH_MAX_STEPS` and `COMMAND_BATCH_MAX_BYTES` to lower the default
50,000-step and 8 MiB limits or raise the byte limit up to 16 MiB.

## Submit

`POST /v1/tenants/{tenant}/preview/{app}/batches`

Send `Content-Type: application/json`. Supply a caller-generated UUID
`key` and either `scope.revision` or both `scope.dataset_id` and
`scope.binding_version`. Steps run in request order. The response arrives
only after all effects and the receipt commit.

```json
{
  "key": "49c5acbb-f275-4636-b9c7-f693fae8071d",
  "scope": {"revision": 1},
  "steps": [
    {"create": {
      "entity": "entity.contact",
      "values": {"field.contact.name": "Opening customer", "field.contact.status": "active"},
      "cancel": {"field": "field.contact.status", "option": "inactive"}
    }},
    {"patch": {
      "entity": "entity.contact",
      "id": "$step:1.id",
      "expected_version": 1,
      "values": {"field.contact.name": "Imported customer"}
    }}
  ]
}
```

- Each step has exactly one of `create`, `patch`, `journal` and `movement`.
  A create supplies a cancellation option for a writable application enum.
  A patch supplies the expected version and the values it changes.
- `$step:N.id` selects the record created at earlier one-based step `N`.
  Use it in a patch ID, a string record field, or the record ID of a journal
  or movement source with the matching application and entity. The
  `$step:` prefix is reserved in these inputs.
- Journal and movement parameters follow the
  [ERP pack API](ERP_PACKS_V1.md). The batch generates the pack request keys
  and posts every journal. Stock movements support receipts, issues,
  transfers and adjustments. Reservation-consuming issues use the
  standalone stock route. A cell with more than 1,000 open FIFO layers
  exceeds the batch costing limit.
- HTTP 200 includes `id`, `key`, `step_count`, `created_record_ids`,
  `journal_ids`, `movement_ids`, `committed_at`, `caller` and
  `content_hash`. A stock-generated journal is included among the journal
  IDs. The content hash is lowercase SHA-256 of the exact request bytes.
  A replay for the same key and bytes returns the same receipt. A changed
  body returns `409 batch_key_reused`.
- A failed step returns a stable `code` and a one-based `step_index`.
  The entire batch rolls back. Batch-level errors such as invalid scope and
  a contended ledger fence omit the index. Denial audit can commit after the
  failed transaction. After a timeout or dropped reply, reuse the original
  caller, key and bytes to reconcile.
- Batch processing requires a writable preview revision or binding. It
  preserves record outbox events and skips automatic record-triggered
  workflow starts.

## Reverse

`POST /v1/tenants/{tenant}/preview/{app}/batches/{id}/reverse`

An active workspace owner supplies `date` and `original_content_hash` from
the reviewed import receipt. A journal reversal needs an open accounting
period on that civil date. The endpoint applies regular application and pack policy,
restores prior patches, cancels the import's newly created records, and
appends the mirror journals and stock movements. The reversal receipt
contains `reverses_id` and the compensating posting IDs. Repeat with the
same bytes and original batch ID to receive that receipt.

A later tenant ledger change returns `409 batch_ledger_advanced`. A racing
writer can also return a conflict. Commit and reversal each use a single
transaction. Posting after a completed reversal is permitted under the
ordinary policy and ledger rules.

The public Go package `github.com/Karthikeyan49/Framwork/fwclient` provides
`SubmitBatch`, `ReverseBatch`, the four typed step builders and `StepID`.
