package querybuilder

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// QuotaKeys lists the KEYED BY values a quota accepts, as ClickHouse reports them in system.quotas.keys joined with a comma.
var QuotaKeys = []string{
	"user_name",
	"ip_address",
	"forwarded_ip_address",
	"client_key",
	"client_key,user_name",
	"client_key,ip_address",
	"normalized_query_hash",
}

var (
	// ClickHouse only accepts lowercase resource type names after MAX, e.g. `MAX read_rows = 10`.
	quotaLimitNameRegex  = regexp.MustCompile(`^[a-z_]+$`)
	quotaLimitValueRegex = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

// QuotaLimit is one `<resource type> = <value>` item of a MAX clause, e.g. read_rows = 1000.
type QuotaLimit struct {
	// Name is the lowercase ClickHouse resource type, e.g. read_rows or execution_time.
	Name string
	// Value is the decimal limit; fractional values are only meaningful for execution_time.
	Value string
}

// QuotaInterval is one FOR INTERVAL clause. An interval without limits is rendered as TRACKING ONLY.
type QuotaInterval struct {
	Seconds    uint32
	Randomized bool
	Limits     []QuotaLimit
}

func (i QuotaInterval) clause() (string, error) {
	if i.Seconds == 0 {
		return "", fmt.Errorf("quota interval duration must be positive")
	}

	var sb strings.Builder
	sb.WriteString("FOR ")
	if i.Randomized {
		sb.WriteString("RANDOMIZED ")
	}
	fmt.Fprintf(&sb, "INTERVAL %d second", i.Seconds)

	if len(i.Limits) == 0 {
		sb.WriteString(" TRACKING ONLY")
		return sb.String(), nil
	}

	limits := make([]string, 0, len(i.Limits))
	for _, l := range i.Limits {
		if !quotaLimitNameRegex.MatchString(l.Name) {
			return "", fmt.Errorf("invalid quota limit name %q", l.Name)
		}
		if !quotaLimitValueRegex.MatchString(l.Value) {
			return "", fmt.Errorf("invalid value %q for quota limit %s", l.Value, l.Name)
		}
		limits = append(limits, fmt.Sprintf("%s = %s", l.Name, l.Value))
	}
	sb.WriteString(" MAX ")
	sb.WriteString(strings.Join(limits, ", "))

	return sb.String(), nil
}

func quotaKeyedByClause(keys string) (string, error) {
	if keys == "" {
		return "NOT KEYED", nil
	}
	if !slices.Contains(QuotaKeys, keys) {
		return "", fmt.Errorf("invalid quota key %q", keys)
	}
	return "KEYED BY " + strings.ReplaceAll(keys, ",", ", "), nil
}

// quotaIntervalsClause renders the intervals to set followed by the ones to remove with NO LIMITS.
// ClickHouse separates FOR INTERVAL clauses with commas and no other quota clause.
func quotaIntervalsClause(intervals []QuotaInterval, remove []uint32) (string, error) {
	clauses := make([]string, 0, len(intervals)+len(remove))
	for _, i := range intervals {
		c, err := i.clause()
		if err != nil {
			return "", err
		}
		clauses = append(clauses, c)
	}
	for _, seconds := range remove {
		clauses = append(clauses, fmt.Sprintf("FOR INTERVAL %d second NO LIMITS", seconds))
	}
	return strings.Join(clauses, ", "), nil
}

// CreateQuota builds CREATE QUOTA statements.
type CreateQuota struct {
	name             string
	clusterName      *string
	keyedBy          string
	intervals        []QuotaInterval
	granteeNames     []string
	granteeAll       bool
	granteeAllExcept []string
}

// NewCreateQuota creates a new CreateQuota builder.
func NewCreateQuota(name string) *CreateQuota {
	return &CreateQuota{name: name}
}

// WithCluster sets the cluster name for the CREATE statement.
func (c *CreateQuota) WithCluster(clusterName *string) *CreateQuota {
	c.clusterName = clusterName
	return c
}

// KeyedBy sets the quota key, one of QuotaKeys. An empty key creates a quota that is not keyed.
func (c *CreateQuota) KeyedBy(keys string) *CreateQuota {
	c.keyedBy = keys
	return c
}

// Intervals sets the FOR INTERVAL clauses.
func (c *CreateQuota) Intervals(intervals []QuotaInterval) *CreateQuota {
	c.intervals = intervals
	return c
}

// Grantees sets the TO clause: the names, ALL, or ALL EXCEPT the names in allExcept. Nothing set means no TO clause.
func (c *CreateQuota) Grantees(names []string, all bool, allExcept []string) *CreateQuota {
	c.granteeNames = names
	c.granteeAll = all
	c.granteeAllExcept = allExcept
	return c
}

// Build generates the CREATE QUOTA SQL statement.
func (c *CreateQuota) Build() (string, error) {
	if c.name == "" {
		return "", fmt.Errorf("quota name cannot be empty")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "CREATE QUOTA %s", backtick(c.name))

	if c.clusterName != nil && *c.clusterName != "" {
		fmt.Fprintf(&sb, " ON CLUSTER %s", backtick(*c.clusterName))
	}

	if c.keyedBy != "" {
		keyedBy, err := quotaKeyedByClause(c.keyedBy)
		if err != nil {
			return "", err
		}
		sb.WriteString(" " + keyedBy)
	}

	intervals, err := quotaIntervalsClause(c.intervals, nil)
	if err != nil {
		return "", err
	}
	if intervals != "" {
		sb.WriteString(" " + intervals)
	}

	if grantees := granteeClause(c.granteeNames, c.granteeAll, c.granteeAllExcept); grantees != "" {
		sb.WriteString(" TO " + grantees)
	}

	return sb.String(), nil
}

// AlterQuota builds ALTER QUOTA statements.
type AlterQuota struct {
	name             string
	clusterName      *string
	renameTo         *string
	keyedBy          *string
	intervals        []QuotaInterval
	removeIntervals  []uint32
	grantees         bool
	granteeNames     []string
	granteeAll       bool
	granteeAllExcept []string
}

// NewAlterQuota creates a new AlterQuota builder for the quota currently named name.
func NewAlterQuota(name string) *AlterQuota {
	return &AlterQuota{name: name}
}

// WithCluster sets the cluster name for the ALTER statement.
func (a *AlterQuota) WithCluster(clusterName *string) *AlterQuota {
	a.clusterName = clusterName
	return a
}

// RenameTo renames the quota. The rename is emitted only when the new name differs from the current one.
func (a *AlterQuota) RenameTo(newName string) *AlterQuota {
	a.renameTo = &newName
	return a
}

// KeyedBy sets the quota key, one of QuotaKeys. An empty key makes the quota not keyed.
func (a *AlterQuota) KeyedBy(keys string) *AlterQuota {
	a.keyedBy = &keys
	return a
}

// Intervals sets FOR INTERVAL clauses. Each one replaces all limits of the interval with the same duration.
func (a *AlterQuota) Intervals(intervals []QuotaInterval) *AlterQuota {
	a.intervals = intervals
	return a
}

// RemoveIntervals removes the intervals with these durations in seconds.
func (a *AlterQuota) RemoveIntervals(seconds []uint32) *AlterQuota {
	a.removeIntervals = seconds
	return a
}

// Grantees sets the TO clause: the names, ALL, or ALL EXCEPT the names in allExcept. Nothing set means TO NONE.
func (a *AlterQuota) Grantees(names []string, all bool, allExcept []string) *AlterQuota {
	a.grantees = true
	a.granteeNames = names
	a.granteeAll = all
	a.granteeAllExcept = allExcept
	return a
}

// Build generates the ALTER QUOTA SQL statement.
func (a *AlterQuota) Build() (string, error) {
	if a.name == "" {
		return "", fmt.Errorf("quota name cannot be empty")
	}

	clauses := make([]string, 0)

	if a.renameTo != nil && *a.renameTo != a.name {
		if *a.renameTo == "" {
			return "", fmt.Errorf("new quota name cannot be empty")
		}
		clauses = append(clauses, "RENAME TO "+backtick(*a.renameTo))
	}

	if a.keyedBy != nil {
		keyedBy, err := quotaKeyedByClause(*a.keyedBy)
		if err != nil {
			return "", err
		}
		clauses = append(clauses, keyedBy)
	}

	intervals, err := quotaIntervalsClause(a.intervals, a.removeIntervals)
	if err != nil {
		return "", err
	}
	if intervals != "" {
		clauses = append(clauses, intervals)
	}

	if a.grantees {
		grantees := granteeClause(a.granteeNames, a.granteeAll, a.granteeAllExcept)
		if grantees == "" {
			grantees = "NONE"
		}
		clauses = append(clauses, "TO "+grantees)
	}

	if len(clauses) == 0 {
		return "", fmt.Errorf("at least one change must be specified for ALTER QUOTA")
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "ALTER QUOTA %s", backtick(a.name))

	if a.clusterName != nil && *a.clusterName != "" {
		fmt.Fprintf(&sb, " ON CLUSTER %s", backtick(*a.clusterName))
	}

	// Quota clauses are separated by spaces; a comma would start another FOR INTERVAL clause.
	sb.WriteString(" " + strings.Join(clauses, " "))

	return sb.String(), nil
}
