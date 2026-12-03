# Data dictionary: `app.procurement`

- Format: `data-dictionary-v1`
- Namespace: `example.procurement`
- Schema version: `1.6.0`
- IR version: `1.6.0`
- IR hash: `268ca91cd99447a22d354bf875c2307c0d7f760f6e05318fd23e4cb4795d6d98`

## Entities

### Purchase order (`entity.order`)

| Field | Label | Type | Required | Unique | Details |
|---|---|---|---|---|---|
| `field.order.id` | Identifier | string | yes | no | record identifier |
| `field.order.number` | Order number | string | yes | no |  |
| `field.order.placed` | Placed on | date | no | no |  |
| `field.order.total` | Total | money | no | no | currency EUR |
| `field.order.vendor` | Vendor | reference | yes | no | references `entity.vendor` |

Composite unique constraints:

- `unique.order.vendor_number`: `field.order.number`, `field.order.vendor`

### Vendor (`entity.vendor`)

| Field | Label | Type | Required | Unique | Details |
|---|---|---|---|---|---|
| `field.vendor.active` | Active | bool | yes | no |  |
| `field.vendor.code` | Vendor code \| short | string | no | yes |  |
| `field.vendor.credit_limit` | Credit limit | decimal | no | no |  |
| `field.vendor.employees` | Employees | integer | no | no |  |
| `field.vendor.id` | Identifier | string | yes | no | record identifier |
| `field.vendor.name` | Name | string | yes | no |  |
| `field.vendor.tier` | Tier | enum | no | no | values: gold, silver |

Referenced by: `field.order.vendor`

Rules: `rule.vendor.named`

Workflows: `workflow.vendor.onboard`

## Relationships

| Relationship | Label | From | To | Cardinality |
|---|---|---|---|---|
| `relationship.order.vendor` | Ordered from | `field.order.vendor` | `field.vendor.id` | many_to_one |

## Policies summary

Default deny. A tenant role must grant data.entity, data.field and data.row actions; DataScope row predicates, field policy and forced row-level security apply to every read and write. Role grants are tenant configuration and are not part of the application.

### Rules

| Rule | Label | Entity | Result |
|---|---|---|---|
| `rule.vendor.named` | Named vendor | `entity.vendor` | bool |

### Workflows

#### Vendor onboarding (`workflow.vendor.onboard`)

- Entity: `entity.vendor`
- Trigger: manual
- Approval `state.approval`: roles `admin`, `owner`
- Tool `state.lookup`: `tool.vendor_lookup@1.0.0` (side effect READ, approval NONE)
- Tool `state.notify`: `tool.vendor_notify@1.0.0` (side effect WRITE, approval REQUIRED)
- Local activities: `local.noop`
