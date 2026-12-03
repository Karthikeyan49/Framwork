// These counters record the operational outcomes that M15 alerts on (ADR073): entitlement
// denials (R-020), service token exchanges (R-002), refused complete-document reads (R-017),
// failed workflow approval outcomes (R-016) and residency refusals of the AI route. Every
// attribute value comes from a closed list; a tenant, actor, application or record never
// becomes a metric attribute. A failing instrument never changes the request it observes.
package observability

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const meterName = "framework/operations"

// Metric names (OTel style; Prometheus exports them with dots replaced and a _total suffix).
const (
	EntitlementDeniedMetric  = "framework.entitlement.denied"
	ServiceTokenMetric       = "framework.service_token.exchanges"
	DocumentRefusedMetric    = "framework.document.refused"
	WorkflowOutcomeMetric    = "framework.workflow.outcome.failed"
	AIResidencyRefusedMetric = "framework.ai.residency.refused"
	otherValue               = "other"
	attributeSurface         = "surface"
	attributeOutcome         = "outcome"
	attributeReason          = "reason"
	attributeCause           = "cause"
	descriptionEntitlement   = "Effects refused by a tenant write entitlement (R-020)"
	descriptionServiceToken  = "Service principal token exchanges by outcome (R-002)"
	descriptionDocument      = "Complete-document reads refused as incomplete or over the child limit (R-017)"
	descriptionWorkflow      = "Approval outcomes that could not update their record (R-016)"
	descriptionAIResidency   = "AI proposals refused because the provider region is outside the tenant home region"
	OutcomeIssued            = "issued"
	OutcomeDenied            = "denied"
	OutcomeReplayed          = "replayed"
	OutcomeRateLimited       = "rate_limited"
	OutcomeUnavailable       = "unavailable"
	ReasonIncomplete         = "incomplete"
	ReasonLimit              = "limit"
	CauseDenied              = "denied"
	CauseConflict            = "conflict"
	CauseInvalid             = "invalid"
	SurfaceAPI               = "api"
	SurfaceEvent             = "event"
	SurfaceWorkflow          = "workflow"
)

type instruments struct {
	entitlement, serviceToken, document, workflow, residency metric.Int64Counter
}

var (
	once    sync.Once
	counter instruments
	ready   bool
)

func load() bool {
	once.Do(func() {
		meter := otel.Meter(meterName)
		var errs [5]error
		counter.entitlement, errs[0] = meter.Int64Counter(EntitlementDeniedMetric, metric.WithDescription(descriptionEntitlement))
		counter.serviceToken, errs[1] = meter.Int64Counter(ServiceTokenMetric, metric.WithDescription(descriptionServiceToken))
		counter.document, errs[2] = meter.Int64Counter(DocumentRefusedMetric, metric.WithDescription(descriptionDocument))
		counter.workflow, errs[3] = meter.Int64Counter(WorkflowOutcomeMetric, metric.WithDescription(descriptionWorkflow))
		counter.residency, errs[4] = meter.Int64Counter(AIResidencyRefusedMetric, metric.WithDescription(descriptionAIResidency))
		ready = true
		for _, err := range errs {
			ready = ready && err == nil
		}
	})
	return ready
}

func closed(value string, allowed ...string) string {
	for _, a := range allowed {
		if value == a {
			return value
		}
	}
	return otherValue
}

func add(ctx context.Context, pick func(instruments) metric.Int64Counter, kv ...attribute.KeyValue) {
	defer func() { _ = recover() }()
	if !load() {
		return
	}
	pick(counter).Add(ctx, 1, metric.WithAttributes(kv...))
}

// EntitlementDenied counts one effect refused by the write entitlement on surface api,
// event or workflow.
func EntitlementDenied(ctx context.Context, surface string) {
	add(ctx, func(i instruments) metric.Int64Counter { return i.entitlement },
		attribute.String(attributeSurface, closed(surface, SurfaceAPI, SurfaceEvent, SurfaceWorkflow)))
}

// ServiceTokenExchange counts one token exchange by outcome.
func ServiceTokenExchange(ctx context.Context, outcome string) {
	add(ctx, func(i instruments) metric.Int64Counter { return i.serviceToken },
		attribute.String(attributeOutcome, closed(outcome, OutcomeIssued, OutcomeDenied, OutcomeReplayed, OutcomeRateLimited, OutcomeUnavailable)))
}

// DocumentRefused counts one complete-document read refused as incomplete or over the limit.
func DocumentRefused(ctx context.Context, reason string) {
	add(ctx, func(i instruments) metric.Int64Counter { return i.document },
		attribute.String(attributeReason, closed(reason, ReasonIncomplete, ReasonLimit)))
}

// WorkflowOutcomeFailed counts one approval outcome that could not update its record.
func WorkflowOutcomeFailed(ctx context.Context, cause string) {
	add(ctx, func(i instruments) metric.Int64Counter { return i.workflow },
		attribute.String(attributeCause, closed(cause, CauseDenied, CauseConflict, CauseInvalid)))
}

// AIResidencyRefused counts one AI proposal refused by the residency rule.
func AIResidencyRefused(ctx context.Context) {
	add(ctx, func(i instruments) metric.Int64Counter { return i.residency })
}
