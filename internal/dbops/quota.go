package dbops

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/pingcap/errors"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/clickhouseclient"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/querybuilder"
)

// Quota resource types and key that older ClickHouse versions don't have.
const (
	QuotaFailedSequentialAuthentications = "failed_sequential_authentications"
	QuotaQueriesPerNormalizedHash        = "queries_per_normalized_hash"
	QuotaWrittenRows                     = "written_rows"
	QuotaKeyNormalizedQueryHash          = "normalized_query_hash"
)

// QuotaCountLimits lists the quota resource types with integer limits, as named after MAX in CREATE QUOTA.
// Their system.quota_limits columns are named max_<resource type>.
var QuotaCountLimits = []string{
	"queries",
	"query_selects",
	"query_inserts",
	"errors",
	"result_rows",
	"result_bytes",
	"read_rows",
	"read_bytes",
	"written_bytes",
	QuotaWrittenRows,
	QuotaFailedSequentialAuthentications,
	QuotaQueriesPerNormalizedHash,
}

// QuotaExecutionTime is the quota resource type limiting the execution time in seconds.
const QuotaExecutionTime = "execution_time"

// QuotaMinVersions maps quota resource types and keys that older ClickHouse versions don't know to the first version having them.
var QuotaMinVersions = map[string]string{
	QuotaFailedSequentialAuthentications: "24.2",
	QuotaQueriesPerNormalizedHash:        "26.4",
	QuotaKeyNormalizedQueryHash:          "26.4",
	QuotaWrittenRows:                     "26.10",
}

type QuotaInterval struct {
	// Duration of the interval in seconds.
	Duration   uint32
	Randomized bool
	// Limits maps the resource types from QuotaCountLimits that have a limit to the limit.
	Limits map[string]uint64
	// MaxExecutionTime is the execution time limit in seconds, nil when unlimited.
	MaxExecutionTime *float64
}

type Quota struct {
	ID   string
	Name string
	// KeyedBy is one of querybuilder.QuotaKeys, or empty when the quota is not keyed.
	KeyedBy string
	// Intervals sorted by duration.
	Intervals        []QuotaInterval
	GranteeNames     []string
	GranteeAll       bool
	GranteeAllExcept []string
}

// QuotaFeatureSupported reports whether the server knows the quota resource type or key.
func (f CapabilityFlags) QuotaFeatureSupported(name string) bool {
	switch name {
	case QuotaFailedSequentialAuthentications:
		return f.QuotaFailedSequentialAuthentications
	case QuotaQueriesPerNormalizedHash, QuotaKeyNormalizedQueryHash:
		return f.QuotaNormalizedQueryHash
	case QuotaWrittenRows:
		return f.QuotaWrittenRows
	}
	return true
}

func (q Quota) intervalsSQL() []querybuilder.QuotaInterval {
	intervals := make([]querybuilder.QuotaInterval, 0, len(q.Intervals))
	for _, i := range q.Intervals {
		limits := make([]querybuilder.QuotaLimit, 0)
		for _, name := range QuotaCountLimits {
			if v, ok := i.Limits[name]; ok {
				limits = append(limits, querybuilder.QuotaLimit{Name: name, Value: strconv.FormatUint(v, 10)})
			}
		}
		if i.MaxExecutionTime != nil {
			limits = append(limits, querybuilder.QuotaLimit{Name: QuotaExecutionTime, Value: strconv.FormatFloat(*i.MaxExecutionTime, 'f', -1, 64)})
		}
		intervals = append(intervals, querybuilder.QuotaInterval{Seconds: i.Duration, Randomized: i.Randomized, Limits: limits})
	}
	return intervals
}

func (i *impl) CreateQuota(ctx context.Context, quota Quota, clusterName *string) (*Quota, error) {
	sql, err := querybuilder.NewCreateQuota(quota.Name).
		WithCluster(clusterName).
		KeyedBy(quota.KeyedBy).
		Intervals(quota.intervalsSQL()).
		Grantees(quota.GranteeNames, quota.GranteeAll, quota.GranteeAllExcept).
		Build()
	if err != nil {
		return nil, errors.WithMessage(err, "error building query")
	}

	err = i.clickhouseClient.Exec(ctx, sql)
	if err != nil {
		return nil, errors.WithMessage(err, "error running query")
	}

	return retryWithBackoff(ctx, "quota", quota.Name, func() (*Quota, error) {
		return i.FindQuotaByName(ctx, quota.Name, clusterName)
	}, i.readAfterWriteTimeoutArgs()...)
}

// GetQuota returns the quota with the id, or nil when there is none.
func (i *impl) GetQuota(ctx context.Context, id string, clusterName *string) (*Quota, error) {
	// With local_directory storage every replica gives the quota its own id, so look on all of them.
	sql, err := querybuilder.NewSelect(
		[]querybuilder.Field{
			querybuilder.NewField("id").ToString(),
			querybuilder.NewField("name"),
			// keys is an Array(Enum8) and apply_to_* are Array(String): flatten them to a String,
			// which both the native and the http clients can read.
			querybuilder.NewRawField("arrayStringConcat(arrayMap(k -> toString(k), keys), ',')", "keys"),
			querybuilder.NewField("apply_to_all"),
			querybuilder.NewRawField("arrayStringConcat(apply_to_list, '\\n')", "apply_to_list"),
			querybuilder.NewRawField("arrayStringConcat(apply_to_except, '\\n')", "apply_to_except"),
		},
		"system.quotas",
	).WithClusterAllReplicas(clusterName).Where(querybuilder.WhereEquals("id", id)).Build()
	if err != nil {
		return nil, errors.WithMessage(err, "error building query")
	}

	var quota *Quota
	err = i.clickhouseClient.Select(ctx, sql, func(data clickhouseclient.Row) error {
		var q Quota
		var err error
		if q.ID, err = data.GetString("id"); err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'id' field")
		}
		if q.Name, err = data.GetString("name"); err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'name' field")
		}
		if q.KeyedBy, err = data.GetString("keys"); err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'keys' field")
		}
		if q.GranteeAll, err = data.GetBool("apply_to_all"); err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'apply_to_all' field")
		}
		applyToList, err := data.GetString("apply_to_list")
		if err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'apply_to_list' field")
		}
		applyToExcept, err := data.GetString("apply_to_except")
		if err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'apply_to_except' field")
		}
		q.GranteeNames = splitNonEmpty(applyToList)
		q.GranteeAllExcept = splitNonEmpty(applyToExcept)
		// With replicated storage and a cluster name every replica returns the same quota.
		quota = &q
		return nil
	})
	if err != nil {
		return nil, errors.WithMessage(err, "error running query")
	}

	if quota == nil {
		return nil, nil
	}

	quota.Intervals, err = i.getQuotaIntervals(ctx, id, clusterName)
	if err != nil {
		return nil, err
	}

	return quota, nil
}

func (i *impl) getQuotaIntervals(ctx context.Context, id string, clusterName *string) ([]QuotaInterval, error) {
	capabilityFlags, err := i.GetCapabilityFlags(ctx)
	if err != nil {
		return nil, errors.WithMessage(err, "error checking ClickHouse capabilities")
	}

	// system.quota_limits has no quota id. Select the quota's name by id on each replica, so that only the replica
	// owning the id returns limits.
	subquery, err := querybuilder.NewSelect([]querybuilder.Field{querybuilder.NewField("name")}, "system.quotas").
		Where(querybuilder.WhereEquals("id", id)).
		Build()
	if err != nil {
		return nil, errors.WithMessage(err, "error building query")
	}

	limits := make([]string, 0, len(QuotaCountLimits))
	for _, name := range QuotaCountLimits {
		if capabilityFlags.QuotaFeatureSupported(name) {
			limits = append(limits, name)
		}
	}

	fields := []querybuilder.Field{
		querybuilder.NewRawField("toUInt64(duration)", "duration"),
		querybuilder.NewField("is_randomized_interval"),
		// Nullable(UInt64) and Nullable(Float64) are read as Nullable(String), which both clients support.
		querybuilder.NewRawField("toString(max_execution_time)", "max_execution_time"),
	}
	for _, name := range limits {
		fields = append(fields, querybuilder.NewRawField(fmt.Sprintf("toString(max_%s)", name), "max_"+name))
	}

	sql, err := querybuilder.NewSelect(fields, "system.quota_limits").
		WithClusterAllReplicas(clusterName).
		Where(querybuilder.WhereInSubquery("quota_name", subquery)).
		Build()
	if err != nil {
		return nil, errors.WithMessage(err, "error building query")
	}

	// Keyed by duration: with replicated storage and a cluster name every replica returns the same limits.
	byDuration := make(map[uint32]QuotaInterval)
	err = i.clickhouseClient.Select(ctx, sql, func(data clickhouseclient.Row) error {
		duration, err := data.GetUInt64("duration")
		if err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'duration' field")
		}
		randomized, err := data.GetBool("is_randomized_interval")
		if err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'is_randomized_interval' field")
		}

		interval := QuotaInterval{
			Duration:   uint32(duration), // nolint:gosec // system.quota_limits.duration is a UInt32
			Randomized: randomized,
			Limits:     make(map[string]uint64),
		}

		executionTime, err := data.GetNullableString("max_execution_time")
		if err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'max_execution_time' field")
		}
		if executionTime != nil {
			v, err := strconv.ParseFloat(*executionTime, 64)
			if err != nil {
				return errors.WithMessage(err, "error parsing 'max_execution_time' field")
			}
			interval.MaxExecutionTime = &v
		}

		for _, name := range limits {
			value, err := data.GetNullableString("max_" + name)
			if err != nil {
				return errors.WithMessage(err, fmt.Sprintf("error scanning query result, missing 'max_%s' field", name))
			}
			if value == nil {
				continue
			}
			v, err := strconv.ParseUint(*value, 10, 64)
			if err != nil {
				return errors.WithMessage(err, fmt.Sprintf("error parsing 'max_%s' field", name))
			}
			interval.Limits[name] = v
		}

		byDuration[interval.Duration] = interval
		return nil
	})
	if err != nil {
		return nil, errors.WithMessage(err, "error running query")
	}

	intervals := make([]QuotaInterval, 0, len(byDuration))
	for _, interval := range byDuration {
		intervals = append(intervals, interval)
	}
	slices.SortFunc(intervals, func(a, b QuotaInterval) int {
		return int(a.Duration) - int(b.Duration)
	})

	return intervals, nil
}

// FindQuotaByName returns the quota with the name, or nil when there is none.
func (i *impl) FindQuotaByName(ctx context.Context, name string, clusterName *string) (*Quota, error) {
	sql, err := querybuilder.NewSelect(
		[]querybuilder.Field{querybuilder.NewField("id").ToString()},
		"system.quotas",
	).Where(querybuilder.WhereEquals("name", name)).WithCluster(clusterName).Build()
	if err != nil {
		return nil, errors.WithMessage(err, "error building query")
	}

	var id string
	err = i.clickhouseClient.Select(ctx, sql, func(data clickhouseclient.Row) error {
		id, err = data.GetString("id")
		if err != nil {
			return errors.WithMessage(err, "error scanning query result, missing 'id' field")
		}
		return nil
	})
	if err != nil {
		return nil, errors.WithMessage(err, "error running query")
	}

	if id == "" {
		return nil, nil
	}

	return i.GetQuota(ctx, id, clusterName)
}

// UpdateQuota re-asserts the whole quota in a single ALTER QUOTA, which keeps the consumption of the intervals it doesn't remove.
func (i *impl) UpdateQuota(ctx context.Context, quota Quota, clusterName *string) (*Quota, error) {
	existing, err := i.GetQuota(ctx, quota.ID, clusterName)
	if err != nil {
		return nil, errors.WithMessage(err, "unable to get existing quota")
	}
	if existing == nil {
		return nil, errors.Errorf("quota with id %q not found", quota.ID)
	}

	desired := make(map[uint32]bool, len(quota.Intervals))
	for _, interval := range quota.Intervals {
		desired[interval.Duration] = true
	}
	remove := make([]uint32, 0)
	for _, interval := range existing.Intervals {
		if !desired[interval.Duration] {
			remove = append(remove, interval.Duration)
		}
	}

	sql, err := querybuilder.NewAlterQuota(existing.Name).
		WithCluster(clusterName).
		RenameTo(quota.Name).
		KeyedBy(quota.KeyedBy).
		Intervals(quota.intervalsSQL()).
		RemoveIntervals(remove).
		Grantees(quota.GranteeNames, quota.GranteeAll, quota.GranteeAllExcept).
		Build()
	if err != nil {
		return nil, errors.WithMessage(err, "error building query")
	}

	err = i.clickhouseClient.Exec(ctx, sql)
	if err != nil {
		return nil, errors.WithMessage(err, "error running query")
	}

	return retryWithBackoff(ctx, "quota", quota.ID, func() (*Quota, error) {
		return i.GetQuota(ctx, quota.ID, clusterName)
	}, i.readAfterWriteTimeoutArgs()...)
}

func (i *impl) DeleteQuota(ctx context.Context, id string, clusterName *string) error {
	quota, err := i.GetQuota(ctx, id, clusterName)
	if err != nil {
		return errors.WithMessage(err, "error getting quota")
	}

	if quota == nil {
		// Already gone, nothing to do.
		return nil
	}

	sql, err := querybuilder.NewDropQuota(quota.Name).WithCluster(clusterName).IfExists(true).Build()
	if err != nil {
		return errors.WithMessage(err, "error building query")
	}

	err = i.clickhouseClient.Exec(ctx, sql)
	if err != nil {
		return errors.WithMessage(err, "error running query")
	}

	return nil
}
