package quota

// Exported for the acceptance tests, which are in the quota_test package to avoid an import cycle through the provider.
var (
	ParseDuration     = parseDuration
	SameExecutionTime = sameExecutionTime
)
