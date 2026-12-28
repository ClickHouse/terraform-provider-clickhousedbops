package querybuilder

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCreateQuota_Build(t *testing.T) {
	tests := []struct {
		name    string
		builder *CreateQuota
		want    string
		wantErr bool
	}{
		{
			name:    "no intervals and no grantees",
			builder: NewCreateQuota("q"),
			want:    "CREATE QUOTA `q`",
		},
		{
			name: "keyed, several intervals, to users",
			builder: NewCreateQuota("service_quota").
				WithCluster(new("cluster1")).
				KeyedBy("user_name").
				Intervals([]QuotaInterval{
					{Seconds: 3600, Limits: []QuotaLimit{{Name: "queries", Value: "1000"}, {Name: "read_rows", Value: "1000000000"}}},
					{Seconds: 86400, Randomized: true, Limits: []QuotaLimit{{Name: "execution_time", Value: "1.5"}}},
					{Seconds: 604800},
				}).
				Grantees([]string{"svc", "reader"}, false, nil),
			want: "CREATE QUOTA `service_quota` ON CLUSTER `cluster1` KEYED BY user_name" +
				" FOR INTERVAL 3600 second MAX queries = 1000, read_rows = 1000000000," +
				" FOR RANDOMIZED INTERVAL 86400 second MAX execution_time = 1.5," +
				" FOR INTERVAL 604800 second TRACKING ONLY" +
				" TO `svc`, `reader`",
		},
		{
			name:    "combined key",
			builder: NewCreateQuota("q").KeyedBy("client_key,user_name"),
			want:    "CREATE QUOTA `q` KEYED BY client_key, user_name",
		},
		{
			name:    "to all",
			builder: NewCreateQuota("q").Grantees(nil, true, nil),
			want:    "CREATE QUOTA `q` TO ALL",
		},
		{
			name:    "to all except",
			builder: NewCreateQuota("q").Grantees(nil, true, []string{"admin"}),
			want:    "CREATE QUOTA `q` TO ALL EXCEPT `admin`",
		},
		{
			name:    "escapes identifiers",
			builder: NewCreateQuota("q`1").Grantees([]string{"u`1"}, false, nil),
			want:    "CREATE QUOTA `q\\`1` TO `u\\`1`",
		},
		{
			name:    "error: empty name",
			builder: NewCreateQuota(""),
			wantErr: true,
		},
		{
			name:    "error: unknown key",
			builder: NewCreateQuota("q").KeyedBy("user_name; DROP"),
			wantErr: true,
		},
		{
			name:    "error: zero duration",
			builder: NewCreateQuota("q").Intervals([]QuotaInterval{{Seconds: 0}}),
			wantErr: true,
		},
		{
			name:    "error: uppercase limit name",
			builder: NewCreateQuota("q").Intervals([]QuotaInterval{{Seconds: 60, Limits: []QuotaLimit{{Name: "READ_ROWS", Value: "1"}}}}),
			wantErr: true,
		},
		{
			name:    "error: invalid limit value",
			builder: NewCreateQuota("q").Intervals([]QuotaInterval{{Seconds: 60, Limits: []QuotaLimit{{Name: "queries", Value: "-1"}}}}),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.builder.Build()
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAlterQuota_Build(t *testing.T) {
	tests := []struct {
		name    string
		builder *AlterQuota
		want    string
		wantErr bool
	}{
		{
			name: "re-assert everything",
			builder: NewAlterQuota("old").
				WithCluster(new("cluster1")).
				RenameTo("new").
				KeyedBy("client_key,ip_address").
				Intervals([]QuotaInterval{{Seconds: 3600, Limits: []QuotaLimit{{Name: "queries", Value: "5"}}}}).
				RemoveIntervals([]uint32{86400, 604800}).
				Grantees([]string{"svc"}, false, nil),
			want: "ALTER QUOTA `old` ON CLUSTER `cluster1` RENAME TO `new` KEYED BY client_key, ip_address" +
				" FOR INTERVAL 3600 second MAX queries = 5," +
				" FOR INTERVAL 86400 second NO LIMITS," +
				" FOR INTERVAL 604800 second NO LIMITS" +
				" TO `svc`",
		},
		{
			name:    "same name is not renamed, not keyed, to none",
			builder: NewAlterQuota("q").RenameTo("q").KeyedBy("").Grantees(nil, false, nil),
			want:    "ALTER QUOTA `q` NOT KEYED TO NONE",
		},
		{
			name:    "to all",
			builder: NewAlterQuota("q").Grantees(nil, true, []string{}),
			want:    "ALTER QUOTA `q` TO ALL",
		},
		{
			name:    "only remove",
			builder: NewAlterQuota("q").RemoveIntervals([]uint32{60}),
			want:    "ALTER QUOTA `q` FOR INTERVAL 60 second NO LIMITS",
		},
		{
			name:    "error: no changes",
			builder: NewAlterQuota("q").RenameTo("q"),
			wantErr: true,
		},
		{
			name:    "error: empty new name",
			builder: NewAlterQuota("q").RenameTo(""),
			wantErr: true,
		},
		{
			name:    "error: unknown key",
			builder: NewAlterQuota("q").KeyedBy("none"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.builder.Build()
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestDropQuota_Build(t *testing.T) {
	got, err := NewDropQuota("q").IfExists(true).WithCluster(new("cluster1")).Build()
	assert.NoError(t, err)
	assert.Equal(t, "DROP QUOTA IF EXISTS `q` ON CLUSTER 'cluster1';", got)
}

func TestWhereInSubquery(t *testing.T) {
	sub, err := NewSelect([]Field{NewField("name")}, "system.quotas").Where(WhereEquals("id", "x")).Build()
	assert.NoError(t, err)

	got, err := NewSelect([]Field{NewField("duration")}, "system.quota_limits").
		WithClusterAllReplicas(new("cluster1")).
		Where(WhereInSubquery("quota_name", sub)).
		Build()
	assert.NoError(t, err)
	assert.Equal(t, "SELECT `duration` FROM clusterAllReplicas('cluster1', `system`.`quota_limits`) WHERE (`quota_name` IN (SELECT `name` FROM `system`.`quotas` WHERE (`id` = 'x')));", got)
}
