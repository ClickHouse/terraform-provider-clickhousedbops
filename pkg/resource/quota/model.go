package quota

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/dbops"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/tfutils"
)

const (
	randomizedAttribute    = "randomized"
	executionTimeAttribute = "max_" + dbops.QuotaExecutionTime
)

type Quota struct {
	ID               types.String `tfsdk:"id"`
	ClusterName      types.String `tfsdk:"cluster_name"`
	Name             types.String `tfsdk:"name"`
	KeyedBy          types.String `tfsdk:"keyed_by"`
	Intervals        types.Map    `tfsdk:"intervals"`
	GranteeNames     types.Set    `tfsdk:"grantee_names"`
	GranteeAllExcept types.Set    `tfsdk:"grantee_all_except"`
}

func limitAttribute(limit string) string {
	return "max_" + limit
}

// intervalAttributeTypes are the attributes of one element of the intervals map.
var intervalAttributeTypes = func() map[string]attr.Type {
	attributeTypes := map[string]attr.Type{
		randomizedAttribute:    types.BoolType,
		executionTimeAttribute: types.Float64Type,
	}
	for _, limit := range dbops.QuotaCountLimits {
		attributeTypes[limitAttribute(limit)] = types.Int64Type
	}
	return attributeTypes
}()

var intervalType = types.ObjectType{AttrTypes: intervalAttributeTypes}

// executionTimeNanoseconds converts seconds to nanoseconds as ClickHouse stores them, dropping the fraction of a nanosecond.
func executionTimeNanoseconds(seconds float64) uint64 {
	return uint64(seconds * 1e9)
}

// sameExecutionTime reports whether ClickHouse stores the configured seconds as the seconds it reports.
// It reports nanoseconds divided by 1e9, so round them back. Above 2^53 nanoseconds (about 104 days)
// a float64 can't hold every nanosecond, so allow for its precision there.
func sameExecutionTime(configured, reported float64) bool {
	a := float64(executionTimeNanoseconds(configured))
	b := math.Round(reported * 1e9)
	return math.Abs(a-b) <= a*1e-15
}

func (m *Quota) toDBOps(ctx context.Context) (dbops.Quota, diag.Diagnostics) {
	var diags diag.Diagnostics

	granteeNames, d := tfutils.SetToStringSlice(ctx, m.GranteeNames)
	diags.Append(d...)

	granteeAllExcept, d := tfutils.SetToStringSlice(ctx, m.GranteeAllExcept)
	diags.Append(d...)

	quota := dbops.Quota{
		ID:               m.ID.ValueString(),
		Name:             m.Name.ValueString(),
		KeyedBy:          m.KeyedBy.ValueString(),
		GranteeNames:     granteeNames,
		GranteeAll:       !m.GranteeAllExcept.IsNull(),
		GranteeAllExcept: granteeAllExcept,
	}

	for key, element := range m.Intervals.Elements() {
		seconds, err := parseDuration(key)
		if err != nil {
			diags.AddAttributeError(path.Root("intervals").AtMapKey(key), "Invalid Quota Interval", err.Error())
			continue
		}

		object, ok := element.(types.Object)
		if !ok {
			diags.AddError("Unexpected Interval Type", fmt.Sprintf("interval %q is a %T", key, element))
			continue
		}
		attributes := object.Attributes()

		interval := dbops.QuotaInterval{
			Duration:   seconds,
			Randomized: attributes[randomizedAttribute].(types.Bool).ValueBool(),
			Limits:     make(map[string]uint64),
		}
		for _, limit := range dbops.QuotaCountLimits {
			value := attributes[limitAttribute(limit)].(types.Int64)
			if !value.IsNull() {
				interval.Limits[limit] = uint64(value.ValueInt64()) // nolint:gosec // validated to be at least 0
			}
		}
		if value := attributes[executionTimeAttribute].(types.Float64); !value.IsNull() {
			interval.MaxExecutionTime = value.ValueFloat64Pointer()
		}

		quota.Intervals = append(quota.Intervals, interval)
	}
	slices.SortFunc(quota.Intervals, func(a, b dbops.QuotaInterval) int {
		return int(a.Duration) - int(b.Duration)
	})

	return quota, diags
}

// fromDBOps sets the model from the quota on the server. prior is the configuration or state the quota was read for:
// its interval keys and execution times are kept where they mean what the server has, so that the
// same interval written as "60 minutes" or an execution time ClickHouse truncates to whole nanoseconds don't show as changes.
func (m *Quota) fromDBOps(quota *dbops.Quota, prior Quota) diag.Diagnostics {
	var diags diag.Diagnostics

	m.ID = types.StringValue(quota.ID)
	m.Name = types.StringValue(quota.Name)
	m.KeyedBy = types.StringNull()
	if quota.KeyedBy != "" {
		m.KeyedBy = types.StringValue(quota.KeyedBy)
	}

	priorKeys := make(map[uint32]string)
	priorIntervals := make(map[uint32]map[string]attr.Value)
	if !prior.Intervals.IsNull() && !prior.Intervals.IsUnknown() {
		for key, element := range prior.Intervals.Elements() {
			seconds, err := parseDuration(key)
			if err != nil {
				continue
			}
			priorKeys[seconds] = key
			if object, ok := element.(types.Object); ok {
				priorIntervals[seconds] = object.Attributes()
			}
		}
	}

	m.Intervals = types.MapNull(intervalType)
	if len(quota.Intervals) > 0 {
		elements := make(map[string]attr.Value, len(quota.Intervals))
		for _, interval := range quota.Intervals {
			key, ok := priorKeys[interval.Duration]
			if !ok {
				key = formatDuration(interval.Duration)
			}

			attributes := map[string]attr.Value{
				randomizedAttribute:    types.BoolValue(interval.Randomized),
				executionTimeAttribute: types.Float64Null(),
			}
			for _, limit := range dbops.QuotaCountLimits {
				attributes[limitAttribute(limit)] = types.Int64Null()
				value, ok := interval.Limits[limit]
				if !ok {
					continue
				}
				if value > math.MaxInt64 {
					diags.AddAttributeWarning(
						path.Root("intervals").AtMapKey(key).AtName(limitAttribute(limit)),
						"Quota Limit Out of Range",
						fmt.Sprintf("ClickHouse has %d as the %s limit of quota %q, more than the largest value Terraform supports. It is read as %d, and applying the configuration sets the configured limit.", value, limit, quota.Name, int64(math.MaxInt64)),
					)
					value = math.MaxInt64
				}
				attributes[limitAttribute(limit)] = types.Int64Value(int64(value))
			}
			if interval.MaxExecutionTime != nil {
				attributes[executionTimeAttribute] = types.Float64Value(*interval.MaxExecutionTime)
				if prior, ok := priorIntervals[interval.Duration][executionTimeAttribute].(types.Float64); ok && !prior.IsNull() && !prior.IsUnknown() {
					if sameExecutionTime(prior.ValueFloat64(), *interval.MaxExecutionTime) {
						attributes[executionTimeAttribute] = prior
					}
				}
			}

			object, d := types.ObjectValue(intervalAttributeTypes, attributes)
			diags.Append(d...)
			elements[key] = object
		}

		intervals, d := types.MapValue(intervalType, elements)
		diags.Append(d...)
		m.Intervals = intervals
	}

	m.GranteeNames = types.SetNull(types.StringType)
	m.GranteeAllExcept = types.SetNull(types.StringType)
	if quota.GranteeAll {
		elements := make([]attr.Value, len(quota.GranteeAllExcept))
		for i, s := range quota.GranteeAllExcept {
			elements[i] = types.StringValue(s)
		}
		set, d := types.SetValue(types.StringType, elements)
		diags.Append(d...)
		m.GranteeAllExcept = set
	} else if len(quota.GranteeNames) > 0 {
		set, d := tfutils.StringSliceToSet(quota.GranteeNames)
		diags.Append(d...)
		m.GranteeNames = set
	}

	return diags
}
