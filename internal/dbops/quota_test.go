package dbops

import (
	"context"
	"fmt"
	"math"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/stretchr/testify/require"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/testutils/chcontainer"
)

func TestQuotaCapabilityFlags(t *testing.T) {
	tests := []struct {
		version string
		want    map[string]bool
	}{
		{version: "v24.1.8", want: map[string]bool{"queries": true, "failed_sequential_authentications": false, "normalized_query_hash": false, "queries_per_normalized_hash": false, "written_rows": false}},
		{version: "v26.3.17", want: map[string]bool{"queries": true, "failed_sequential_authentications": true, "normalized_query_hash": false, "queries_per_normalized_hash": false, "written_rows": false}},
		{version: "v26.4.5", want: map[string]bool{"queries": true, "failed_sequential_authentications": true, "normalized_query_hash": true, "queries_per_normalized_hash": true, "written_rows": false}},
		{version: "v26.10.1", want: map[string]bool{"queries": true, "failed_sequential_authentications": true, "normalized_query_hash": true, "queries_per_normalized_hash": true, "written_rows": true}},
	}

	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			flags := NewCapabilityFlags(tt.version)
			for name, want := range tt.want {
				require.Equal(t, want, flags.QuotaFeatureSupported(name), name)
			}
		})
	}
}

func TestQuota(t *testing.T) {
	server := chcontainer.Start(t, "")

	for _, protocol := range protocols {
		raw := server.Client(t, protocol)
		client := newTestClient(t, raw)

		t.Run(protocol, func(t *testing.T) {
			ctx := context.Background()
			user := acctest.RandomWithPrefix("tfacc")
			name := acctest.RandomWithPrefix("tfacc")
			renamed := acctest.RandomWithPrefix("tfacc")
			execOnCleanup(t, raw, fmt.Sprintf("DROP QUOTA IF EXISTS `%s`, `%s`", name, renamed))
			execOnCleanup(t, raw, fmt.Sprintf("DROP USER IF EXISTS `%s`", user))
			mustExec(t, raw, fmt.Sprintf("CREATE USER `%s`", user))

			created, err := client.CreateQuota(ctx, Quota{
				Name:    name,
				KeyedBy: "client_key,user_name",
				Intervals: []QuotaInterval{
					{Duration: 3600, Limits: map[string]uint64{"queries": 1000, "read_rows": 0}, MaxExecutionTime: new(1.001)},
					{Duration: 86400, Randomized: true, Limits: map[string]uint64{}},
					{Duration: 604800, Limits: map[string]uint64{"errors": 5}},
				},
				GranteeNames: []string{user},
			}, nil)
			require.NoError(t, err)
			require.NotEmpty(t, created.ID)
			require.Equal(t, Quota{
				ID:      created.ID,
				Name:    name,
				KeyedBy: "client_key,user_name",
				Intervals: []QuotaInterval{
					{Duration: 3600, Limits: map[string]uint64{"queries": 1000, "read_rows": 0}, MaxExecutionTime: new(1.000999999)},
					{Duration: 86400, Randomized: true, Limits: map[string]uint64{}},
					{Duration: 604800, Limits: map[string]uint64{"errors": 5}},
				},
				GranteeNames: []string{user},
			}, *created)

			found, err := client.FindQuotaByName(ctx, name, nil)
			require.NoError(t, err)
			require.Equal(t, created, found)

			// The test connects as server.Username, so it stays out of these limits: ClickHouse
			// 26.8+ enforces every quota that applies to a user, and 1 query a minute locks it out.
			updated, err := client.UpdateQuota(ctx, Quota{
				ID:   created.ID,
				Name: renamed,
				Intervals: []QuotaInterval{
					{Duration: 60, Limits: map[string]uint64{"queries": 1}},
					{Duration: 3600, Limits: map[string]uint64{"result_rows": 7}},
				},
				GranteeAll:       true,
				GranteeAllExcept: []string{server.Username, user},
			}, nil)
			require.NoError(t, err)
			require.Equal(t, Quota{
				ID:   created.ID,
				Name: renamed,
				Intervals: []QuotaInterval{
					{Duration: 60, Limits: map[string]uint64{"queries": 1}},
					{Duration: 3600, Limits: map[string]uint64{"result_rows": 7}},
				},
				GranteeAll:       true,
				GranteeAllExcept: []string{server.Username, user},
			}, *updated)

			// Nobody and no intervals.
			updated, err = client.UpdateQuota(ctx, Quota{ID: created.ID, Name: renamed}, nil)
			require.NoError(t, err)
			require.Equal(t, Quota{ID: created.ID, Name: renamed, Intervals: []QuotaInterval{}}, *updated)

			// A limit set out of band above the Int64 range reads back as it is.
			mustExec(t, raw, fmt.Sprintf("ALTER QUOTA `%s` FOR INTERVAL 1 hour MAX queries = -1", renamed))
			got, err := client.GetQuota(ctx, created.ID, nil)
			require.NoError(t, err)
			require.Equal(t, []QuotaInterval{{Duration: 3600, Limits: map[string]uint64{"queries": math.MaxUint64}}}, got.Intervals)

			require.NoError(t, client.DeleteQuota(ctx, created.ID, nil))
			got, err = client.GetQuota(ctx, created.ID, nil)
			require.NoError(t, err)
			require.Nil(t, got)

			// Deleting a quota that is gone is not an error.
			require.NoError(t, client.DeleteQuota(ctx, created.ID, nil))
		})
	}
}

func TestCreateQuota_alreadyExists(t *testing.T) {
	server := chcontainer.Start(t, "")
	raw := server.Client(t, "native")
	client := newTestClient(t, raw)

	name := acctest.RandomWithPrefix("tfacc")
	execOnCleanup(t, raw, fmt.Sprintf("DROP QUOTA IF EXISTS `%s`", name))
	mustExec(t, raw, fmt.Sprintf("CREATE QUOTA `%s`", name))

	_, err := client.CreateQuota(context.Background(), Quota{Name: name}, nil)
	require.ErrorContains(t, err, "already exists")
}

// With replicated storage and a cluster name, every replica returns the same quota and limits.
func TestGetQuota_replicas(t *testing.T) {
	server := chcontainer.Start(t, "")
	raw := server.Client(t, "native")
	sharded := &shardedClient{ClickhouseClient: raw, match: "`system`.`quota", shards: 2}
	client := newTestClient(t, sharded)

	name := acctest.RandomWithPrefix("tfacc")
	execOnCleanup(t, raw, fmt.Sprintf("DROP QUOTA IF EXISTS `%s`", name))
	mustExec(t, raw, fmt.Sprintf("CREATE QUOTA `%s` FOR INTERVAL 1 hour MAX queries = 1, FOR INTERVAL 1 day TRACKING ONLY", name))

	found, err := client.FindQuotaByName(context.Background(), name, nil)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.Equal(t, []QuotaInterval{
		{Duration: 3600, Limits: map[string]uint64{"queries": 1}},
		{Duration: 86400, Limits: map[string]uint64{}},
	}, found.Intervals)
	require.Equal(t, 3, sharded.repeated, "selects returning repeated rows")
}
