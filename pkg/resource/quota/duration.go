package quota

import (
	"context"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
)

// durationUnits are the interval units of CREATE QUOTA with their length in seconds, from the largest.
// ClickHouse counts a month as 1/12 of a year and a year as 365.2425 days.
var durationUnits = []struct {
	name    string
	seconds uint64
}{
	{"year", 31556952},
	{"quarter", 7889238},
	{"month", 2629746},
	{"week", 604800},
	{"day", 86400},
	{"hour", 3600},
	{"minute", 60},
	{"second", 1},
}

var durationRegex = regexp.MustCompile(`^([1-9][0-9]*) (second|minute|hour|day|week|month|quarter|year)s?$`)

// parseDuration parses an interval key such as "1 hour" or "90 minutes" into seconds.
func parseDuration(key string) (uint32, error) {
	match := durationRegex.FindStringSubmatch(key)
	if match == nil {
		return 0, fmt.Errorf("expected a positive integer and a unit (second, minute, hour, day, week, month, quarter or year) separated by a space, for example \"1 hour\" or \"90 minutes\"; got %q", key)
	}

	n, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil || n > math.MaxUint32 {
		return 0, fmt.Errorf("%q is longer than the longest quota interval, %d seconds", key, uint32(math.MaxUint32))
	}

	for _, unit := range durationUnits {
		if unit.name == match[2] {
			if n > math.MaxUint32/unit.seconds {
				return 0, fmt.Errorf("%q is longer than the longest quota interval, %d seconds", key, uint32(math.MaxUint32))
			}
			return uint32(n * unit.seconds), nil // nolint:gosec // checked above
		}
	}

	return 0, fmt.Errorf("unknown unit in %q", key)
}

// formatDuration writes seconds in the largest unit that divides them, for example 5400 as "90 minutes".
func formatDuration(seconds uint32) string {
	for _, unit := range durationUnits {
		if uint64(seconds)%unit.seconds == 0 {
			n := uint64(seconds) / unit.seconds
			if n == 1 {
				return "1 " + unit.name
			}
			return fmt.Sprintf("%d %ss", n, unit.name)
		}
	}
	// Unreachable: every duration is a whole number of seconds.
	return fmt.Sprintf("%d seconds", seconds)
}

// intervalKeysValidator checks that the keys of the intervals map are durations and no two of them are equal.
type intervalKeysValidator struct{}

func (v intervalKeysValidator) Description(_ context.Context) string {
	return "keys must be distinct durations such as \"1 hour\" or \"90 minutes\""
}

func (v intervalKeysValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v intervalKeysValidator) ValidateMap(_ context.Context, req validator.MapRequest, resp *validator.MapResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	seen := make(map[uint32]string)
	for _, key := range slices.Sorted(maps.Keys(req.ConfigValue.Elements())) {
		seconds, err := parseDuration(key)
		if err != nil {
			resp.Diagnostics.AddAttributeError(req.Path.AtMapKey(key), "Invalid Quota Interval", err.Error())
			continue
		}
		if other, ok := seen[seconds]; ok {
			resp.Diagnostics.AddAttributeError(
				req.Path,
				"Duplicate Quota Interval",
				fmt.Sprintf("%q and %q are the same interval of %d seconds. ClickHouse identifies intervals by duration, so keep one of them.", other, key, seconds),
			)
			continue
		}
		seen[seconds] = key
	}
}
