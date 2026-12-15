package quota

import (
	"context"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseDuration(t *testing.T) {
	tests := []struct {
		key     string
		want    uint32
		wantErr bool
	}{
		{key: "1 second", want: 1},
		{key: "90 minutes", want: 5400},
		{key: "1 hour", want: 3600},
		{key: "2 days", want: 172800},
		{key: "1 week", want: 604800},
		{key: "1 month", want: 2629746},
		{key: "1 quarter", want: 7889238},
		{key: "1 year", want: 31556952},
		{key: "136 years", want: 4291745472},
		{key: "4294967295 seconds", want: 4294967295},
		{key: "4294967296 seconds", wantErr: true},
		{key: "137 years", wantErr: true},
		{key: "99999999999999999999 seconds", wantErr: true},
		{key: "0 hours", wantErr: true},
		{key: "01 hour", wantErr: true},
		{key: "-1 hour", wantErr: true},
		{key: "1.5 hours", wantErr: true},
		{key: "1 Hour", wantErr: true},
		{key: "1  hour", wantErr: true},
		{key: "1hour", wantErr: true},
		{key: "hour", wantErr: true},
		{key: "1 fortnight", wantErr: true},
		{key: "", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			got, err := parseDuration(tt.key)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFormatDuration(t *testing.T) {
	tests := map[uint32]string{
		1:          "1 second",
		59:         "59 seconds",
		60:         "1 minute",
		5400:       "90 minutes",
		3600:       "1 hour",
		172800:     "2 days",
		604800:     "1 week",
		1209600:    "2 weeks",
		2629746:    "1 month",
		5259492:    "2 months",
		7889238:    "1 quarter",
		31556952:   "1 year",
		4294967295: "4294967295 seconds",
	}

	for seconds, want := range tests {
		got := formatDuration(seconds)
		assert.Equal(t, want, got)

		// Every formatted duration parses back to the same seconds.
		parsed, err := parseDuration(got)
		require.NoError(t, err)
		assert.Equal(t, seconds, parsed)
	}
}

func TestIntervalKeysValidator(t *testing.T) {
	tests := []struct {
		name       string
		keys       []string
		wantErrors int
	}{
		{name: "distinct", keys: []string{"1 hour", "1 day", "90 minutes"}},
		{name: "invalid key", keys: []string{"1 hour", "1 fortnight"}, wantErrors: 1},
		{name: "plural and largest units", keys: []string{"2 weeks", "1 month", "4294967295 seconds"}},
		{name: "smaller unit", keys: []string{"60 minutes"}, wantErrors: 1},
		{name: "days of a week", keys: []string{"7 days"}, wantErrors: 1},
		{name: "months of a year", keys: []string{"12 months"}, wantErrors: 1},
		{name: "plural of one", keys: []string{"1 hours"}, wantErrors: 1},
		{name: "singular of many", keys: []string{"2 hour"}, wantErrors: 1},
		{name: "same duration", keys: []string{"1 hour", "60 minutes", "3600 seconds"}, wantErrors: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			elements := make(map[string]attr.Value)
			for _, key := range tt.keys {
				elements[key] = types.StringValue("")
			}
			req := validator.MapRequest{Path: path.Root("intervals"), ConfigValue: types.MapValueMust(types.StringType, elements)}
			resp := validator.MapResponse{}
			intervalKeysValidator{}.ValidateMap(context.Background(), req, &resp)
			assert.Equal(t, tt.wantErrors, resp.Diagnostics.ErrorsCount(), resp.Diagnostics)
		})
	}
}
