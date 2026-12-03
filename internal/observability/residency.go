package observability

// Residency identifies the deployment and its configured collector (ADR073).
// Both labels empty preserves the existing opt-out behavior.
type Residency struct {
	DeploymentRegion, TelemetryRegion string
}

// Restricted disables OTLP export to a mismatched or unclassified collector.
func (r Residency) Restricted() bool {
	return r.DeploymentRegion != "" && r.TelemetryRegion != r.DeploymentRegion
}
