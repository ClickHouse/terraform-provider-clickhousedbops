package quota

import (
	"context"
	"math"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/dbops"
)

// interval builds an element of the intervals map from the attributes that are set.
func interval(t *testing.T, set map[string]attr.Value) attr.Value {
	t.Helper()

	attributes := map[string]attr.Value{
		randomizedAttribute:    types.BoolValue(false),
		executionTimeAttribute: types.Float64Null(),
	}
	for _, limit := range dbops.QuotaCountLimits {
		attributes[limitAttribute(limit)] = types.Int64Null()
	}
	for name, value := range set {
		_, ok := attributes[name]
		require.True(t, ok, "unknown interval attribute %s", name)
		attributes[name] = value
	}

	return types.ObjectValueMust(intervalAttributeTypes, attributes)
}

func intervals(t *testing.T, elements map[string]attr.Value) types.Map {
	t.Helper()
	return types.MapValueMust(intervalType, elements)
}

func TestToDBOps(t *testing.T) {
	model := Quota{
		ID:      types.StringValue("id"),
		Name:    types.StringValue("q"),
		KeyedBy: types.StringValue("client_key,user_name"),
		Intervals: intervals(t, map[string]attr.Value{
			"1 day":  interval(t, map[string]attr.Value{randomizedAttribute: types.BoolValue(true)}),
			"1 hour": interval(t, map[string]attr.Value{"max_queries": types.Int64Value(0), "max_read_rows": types.Int64Value(10), executionTimeAttribute: types.Float64Value(1.5)}),
		}),
		GranteeNames:     types.SetNull(types.StringType),
		GranteeAllExcept: types.SetValueMust(types.StringType, []attr.Value{types.StringValue("admin")}),
	}

	got, diags := model.toDBOps(context.Background())
	require.False(t, diags.HasError(), diags)

	assert.Equal(t, dbops.Quota{
		ID:      "id",
		Name:    "q",
		KeyedBy: "client_key,user_name",
		Intervals: []dbops.QuotaInterval{
			{Duration: 3600, Limits: map[string]uint64{"queries": 0, "read_rows": 10}, MaxExecutionTime: new(1.5)},
			{Duration: 86400, Randomized: true, Limits: map[string]uint64{}},
		},
		GranteeAll:       true,
		GranteeAllExcept: []string{"admin"},
	}, got)
}

func TestFromDBOps(t *testing.T) {
	server := &dbops.Quota{
		ID:      "id",
		Name:    "q",
		KeyedBy: "user_name",
		Intervals: []dbops.QuotaInterval{
			{Duration: 3600, Limits: map[string]uint64{"queries": 1000}, MaxExecutionTime: new(1.000999999)},
			{Duration: 5400, Randomized: true, Limits: map[string]uint64{"read_rows": math.MaxUint64}},
			{Duration: 604800, Limits: map[string]uint64{}},
		},
		GranteeNames: []string{"svc"},
	}

	t.Run("keeps configured keys and execution time", func(t *testing.T) {
		prior := Quota{
			Intervals: intervals(t, map[string]attr.Value{
				"60 minutes": interval(t, map[string]attr.Value{"max_queries": types.Int64Value(1000), executionTimeAttribute: types.Float64Value(1.001)}),
			}),
		}

		var got Quota
		diags := got.fromDBOps(server, prior)
		require.False(t, diags.HasError(), diags)
		// The limit above the Int64 range is read as the largest Int64, with a warning.
		require.Equal(t, 1, diags.WarningsCount(), diags)

		assert.Equal(t, types.StringValue("id"), got.ID)
		assert.Equal(t, types.StringValue("user_name"), got.KeyedBy)
		assert.Equal(t, intervals(t, map[string]attr.Value{
			"60 minutes": interval(t, map[string]attr.Value{"max_queries": types.Int64Value(1000), executionTimeAttribute: types.Float64Value(1.001)}),
			"90 minutes": interval(t, map[string]attr.Value{randomizedAttribute: types.BoolValue(true), "max_read_rows": types.Int64Value(math.MaxInt64)}),
			"1 week":     interval(t, nil),
		}), got.Intervals)
		assert.Equal(t, types.SetValueMust(types.StringType, []attr.Value{types.StringValue("svc")}), got.GranteeNames)
		assert.True(t, got.GranteeAllExcept.IsNull())
	})

	t.Run("reports a changed execution time", func(t *testing.T) {
		prior := Quota{
			Intervals: intervals(t, map[string]attr.Value{
				"1 hour": interval(t, map[string]attr.Value{executionTimeAttribute: types.Float64Value(1.002)}),
			}),
		}

		var got Quota
		got.fromDBOps(server, prior)
		attributes := got.Intervals.Elements()["1 hour"].(types.Object).Attributes()
		assert.Equal(t, types.Float64Value(1.000999999), attributes[executionTimeAttribute])
	})

	t.Run("not keyed, no intervals, to nobody", func(t *testing.T) {
		var got Quota
		diags := got.fromDBOps(&dbops.Quota{ID: "id", Name: "q"}, Quota{})
		require.False(t, diags.HasError(), diags)
		assert.True(t, got.KeyedBy.IsNull())
		assert.True(t, got.Intervals.IsNull())
		assert.True(t, got.GranteeNames.IsNull())
		assert.True(t, got.GranteeAllExcept.IsNull())
	})

	t.Run("to all", func(t *testing.T) {
		var got Quota
		diags := got.fromDBOps(&dbops.Quota{ID: "id", Name: "q", GranteeAll: true}, Quota{})
		require.False(t, diags.HasError(), diags)
		assert.True(t, got.GranteeNames.IsNull())
		assert.Equal(t, types.SetValueMust(types.StringType, []attr.Value{}), got.GranteeAllExcept)
	})
}

func TestSameExecutionTime(t *testing.T) {
	tests := []struct {
		configured float64
		reported   float64
		want       bool
	}{
		{configured: 1.001, reported: 1.000999999, want: true},
		{configured: 0.0000000019, reported: 0.000000001, want: true},
		{configured: 0, reported: 0, want: true},
		{configured: 2.5, reported: 2.5, want: true},
		{configured: maxExecutionTime, reported: maxExecutionTime, want: true},
		{configured: 1.002, reported: 1.000999999, want: false},
		{configured: 1, reported: 1.000000001, want: false},
	}

	for _, tt := range tests {
		assert.Equal(t, tt.want, sameExecutionTime(tt.configured, tt.reported), "configured %v, reported %v", tt.configured, tt.reported)
	}
}

func TestVersionGatedFeatures(t *testing.T) {
	config := Quota{
		KeyedBy: types.StringValue("normalized_query_hash"),
		Intervals: intervals(t, map[string]attr.Value{
			"1 hour": interval(t, map[string]attr.Value{"max_queries": types.Int64Value(1), "max_written_rows": types.Int64Value(1)}),
			"1 day":  interval(t, map[string]attr.Value{"max_failed_sequential_authentications": types.Int64Unknown()}),
		}),
	}

	got := versionGatedFeatures(config)
	names := make([]string, 0, len(got))
	paths := make([]string, 0, len(got))
	for _, feature := range got {
		names = append(names, feature.name)
		paths = append(paths, feature.path.String())
	}
	assert.Equal(t, []string{"normalized_query_hash", "failed_sequential_authentications", "written_rows"}, names)
	assert.Equal(t, []string{"keyed_by", `intervals["1 day"].max_failed_sequential_authentications`, `intervals["1 hour"].max_written_rows`}, paths)

	assert.Empty(t, versionGatedFeatures(Quota{KeyedBy: types.StringValue("user_name"), Intervals: types.MapNull(intervalType)}))
}

func TestExecutionTimePlanModifier(t *testing.T) {
	tests := []struct {
		name   string
		config types.Float64
		state  types.Float64
		want   types.Float64
	}{
		{name: "same nanoseconds keeps state", config: types.Float64Value(1.001), state: types.Float64Value(1.000999999), want: types.Float64Value(1.000999999)},
		{name: "different value plans config", config: types.Float64Value(1.002), state: types.Float64Value(1.000999999), want: types.Float64Value(1.002)},
		{name: "no state plans config", config: types.Float64Value(1.001), state: types.Float64Null(), want: types.Float64Value(1.001)},
		{name: "removed limit plans null", config: types.Float64Null(), state: types.Float64Value(1), want: types.Float64Null()},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := planmodifier.Float64Request{ConfigValue: tt.config, StateValue: tt.state, PlanValue: tt.config}
			resp := planmodifier.Float64Response{PlanValue: tt.config}
			executionTimePlanModifier{}.PlanModifyFloat64(context.Background(), req, &resp)
			assert.Equal(t, tt.want, resp.PlanValue)
		})
	}
}
