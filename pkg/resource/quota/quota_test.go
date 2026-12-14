package quota_test

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/dbops"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/testutils/dbopsclient"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/testutils/nilcompare"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/testutils/resourcebuilder"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/testutils/runner"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/quota"
)

const (
	resourceType = "clickhousedbops_quota"
	resourceName = "foo"

	granteeUserName = "user1"
	granteeRoleName = "role1"

	randomizedAttribute    = "randomized"
	executionTimeAttribute = "max_execution_time"
)

func limitAttribute(limit string) string {
	return "max_" + limit
}

// intervalValue builds an element of the intervals map. All elements of an HCL map need the same type,
// so every attribute that is not set is null, which Terraform treats as not configured.
func intervalValue(set map[string]cty.Value) cty.Value {
	attributes := map[string]cty.Value{
		randomizedAttribute:    cty.NullVal(cty.Bool),
		executionTimeAttribute: cty.NullVal(cty.Number),
	}
	for _, limit := range dbops.QuotaCountLimits {
		attributes[limitAttribute(limit)] = cty.NullVal(cty.Number)
	}
	for name, value := range set {
		attributes[name] = value
	}
	return cty.ObjectVal(attributes)
}

// number reads a number from the state, where it may be a json.Number or a float64.
func number(value interface{}) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	}
	return 0, false
}

func stringsOf(value interface{}) []string {
	list, _ := value.([]interface{})
	result := make([]string, 0, len(list))
	for _, v := range list {
		result = append(result, v.(string))
	}
	slices.Sort(result)
	return result
}

func sorted(values []string) []string {
	result := slices.Clone(values)
	if result == nil {
		result = []string{}
	}
	slices.Sort(result)
	return result
}

func checkNotExists(ctx context.Context, dbopsClient dbops.Client, clusterName *string, attrs map[string]string) (bool, error) {
	name := attrs["name"]
	if name == "" {
		return false, fmt.Errorf("name attribute was not set")
	}

	q, err := dbopsClient.FindQuotaByName(ctx, name, clusterName)
	return q != nil, err
}

// checkAttributes compares the state with the quota on the server.
func checkAttributes(ctx context.Context, dbopsClient dbops.Client, clusterName *string, attrs map[string]interface{}) error {
	id, _ := attrs["id"].(string)
	if id == "" {
		return fmt.Errorf("id attribute was not set")
	}

	if !nilcompare.NilCompare(clusterName, attrs["cluster_name"]) {
		return fmt.Errorf("wrong value for cluster_name attribute")
	}

	q, err := dbopsClient.GetQuota(ctx, id, clusterName)
	if err != nil {
		return err
	}
	if q == nil {
		return fmt.Errorf("quota %q was not found", id)
	}

	if attrs["name"] != q.Name {
		return fmt.Errorf("expected name to be %q, was %q", attrs["name"], q.Name)
	}

	keyedBy, _ := attrs["keyed_by"].(string)
	if keyedBy != q.KeyedBy {
		return fmt.Errorf("expected keyed_by to be %q, was %q", keyedBy, q.KeyedBy)
	}

	intervals, _ := attrs["intervals"].(map[string]interface{})
	if len(intervals) != len(q.Intervals) {
		return fmt.Errorf("expected %d intervals, got %d: %+v", len(intervals), len(q.Intervals), q.Intervals)
	}
	for key, value := range intervals {
		seconds, err := quota.ParseDuration(key)
		if err != nil {
			return err
		}
		index := slices.IndexFunc(q.Intervals, func(i dbops.QuotaInterval) bool { return i.Duration == seconds })
		if index < 0 {
			return fmt.Errorf("interval %q was not found, got %+v", key, q.Intervals)
		}
		got := q.Intervals[index]
		want := value.(map[string]interface{})

		if want[randomizedAttribute] != got.Randomized {
			return fmt.Errorf("interval %q: expected randomized to be %v, was %v", key, want[randomizedAttribute], got.Randomized)
		}
		for _, limit := range dbops.QuotaCountLimits {
			wantLimit, set := number(want[limitAttribute(limit)])
			gotLimit, ok := got.Limits[limit]
			if set != ok || (set && uint64(wantLimit) != gotLimit) {
				return fmt.Errorf("interval %q: expected %s to be %v, was %v (set: %v)", key, limitAttribute(limit), want[limitAttribute(limit)], gotLimit, ok)
			}
		}
		wantTime, set := number(want[executionTimeAttribute])
		if set != (got.MaxExecutionTime != nil) || (set && !quota.SameExecutionTime(wantTime, *got.MaxExecutionTime)) {
			return fmt.Errorf("interval %q: expected %s to be %v, was %v", key, executionTimeAttribute, want[executionTimeAttribute], got.MaxExecutionTime)
		}
	}

	allExcept, granteeAll := attrs["grantee_all_except"]
	granteeAll = granteeAll && allExcept != nil
	if granteeAll != q.GranteeAll {
		return fmt.Errorf("expected apply to all to be %v, was %v", granteeAll, q.GranteeAll)
	}
	if !slices.Equal(stringsOf(allExcept), sorted(q.GranteeAllExcept)) {
		return fmt.Errorf("expected grantee_all_except to be %v, was %v", stringsOf(allExcept), q.GranteeAllExcept)
	}
	if !slices.Equal(stringsOf(attrs["grantee_names"]), sorted(q.GranteeNames)) {
		return fmt.Errorf("expected grantee_names to be %v, was %v", stringsOf(attrs["grantee_names"]), q.GranteeNames)
	}

	// Every replica gives the quota its own id, and the quota must be found by the id of a replica the client is not connected to.
	if clusterName != nil {
		secondID, err := dbopsclient.SecondReplicaID(ctx, "system.quotas", q.Name)
		if err != nil {
			return err
		}
		second, err := dbopsClient.GetQuota(ctx, secondID, clusterName)
		if err != nil {
			return err
		}
		if second == nil {
			return fmt.Errorf("quota with id %q of the second replica was not found", secondID)
		}
		if len(second.Intervals) != len(q.Intervals) {
			return fmt.Errorf("expected %d intervals on the second replica, got %d", len(q.Intervals), len(second.Intervals))
		}
	}

	return nil
}

func TestQuota_acceptance(t *testing.T) {
	clusterName := "cluster1"

	user := func(cluster *string) string {
		b := resourcebuilder.New("clickhousedbops_user", granteeUserName).
			WithStringAttribute("name", granteeUserName).
			WithFunction("password_sha256_hash_wo", "sha256", "test").
			WithIntAttribute("password_sha256_hash_wo_version", 1)
		if cluster != nil {
			b = b.WithStringAttribute("cluster_name", *cluster)
		}
		return b.Build()
	}
	role := func(cluster *string) string {
		b := resourcebuilder.New("clickhousedbops_role", granteeRoleName).
			WithStringAttribute("name", granteeRoleName)
		if cluster != nil {
			b = b.WithStringAttribute("cluster_name", *cluster)
		}
		return b.Build()
	}

	// initial has several intervals, a key and limits of every kind.
	initial := func(cluster *string) string {
		b := resourcebuilder.New(resourceType, resourceName)
		if cluster != nil {
			b = b.WithStringAttribute("cluster_name", *cluster)
		}
		return b.
			WithStringAttribute("name", "service_quota").
			WithStringAttribute("keyed_by", "user_name").
			WithMapAttribute("intervals", map[string]cty.Value{
				"1 hour": intervalValue(map[string]cty.Value{
					"max_queries":          cty.NumberIntVal(1000),
					"max_read_rows":        cty.NumberIntVal(1000000000),
					"max_errors":           cty.NumberIntVal(0),
					executionTimeAttribute: cty.NumberFloatVal(1.001),
				}),
				"1 day":   intervalValue(map[string]cty.Value{randomizedAttribute: cty.True, "max_queries": cty.NumberIntVal(10000)}),
				"2 weeks": intervalValue(nil),
			}).
			WithListResourceFieldReference("grantee_names", "clickhousedbops_user", granteeUserName, "name").
			AddDependency(user(cluster)).
			AddDependency(role(cluster)).
			Build()
	}

	// updated renames the quota, changes the key, a limit and the grantees, removes an interval and adds one.
	// Quotas that apply to everyone also apply to the user the tests connect as, so only those have generous limits.
	updated := func(cluster *string) *string {
		b := resourcebuilder.New(resourceType, resourceName)
		if cluster != nil {
			b = b.WithStringAttribute("cluster_name", *cluster)
		}
		config := b.
			WithStringAttribute("name", "service_quota_renamed").
			WithStringAttribute("keyed_by", "client_key,ip_address").
			WithMapAttribute("intervals", map[string]cty.Value{
				"60 minutes": intervalValue(map[string]cty.Value{"max_queries": cty.NumberIntVal(2000), "max_read_bytes": cty.NumberIntVal(5)}),
				"1 month":    intervalValue(map[string]cty.Value{"max_result_rows": cty.NumberIntVal(7)}),
			}).
			WithListResourceFieldReference("grantee_names", "clickhousedbops_role", granteeRoleName, "name").
			AddDependency(user(cluster)).
			AddDependency(role(cluster)).
			Build()
		return &config
	}

	// minimal has no key and no intervals, so it limits nobody although it applies to everyone.
	minimal := resourcebuilder.New(resourceType, resourceName).
		WithStringAttribute("name", "service_quota").
		WithEmptyListAttribute("grantee_all_except").
		Build()

	// noGrantees sets neither grantee_names nor grantee_all_except.
	noGrantees := resourcebuilder.New(resourceType, resourceName).
		WithStringAttribute("name", "service_quota").
		Build()

	// imported matches the quota importSetup creates.
	imported := resourcebuilder.New(resourceType, resourceName).
		WithStringAttribute("name", "imported_quota").
		WithStringAttribute("keyed_by", "ip_address").
		WithMapAttribute("intervals", map[string]cty.Value{
			"90 minutes": intervalValue(map[string]cty.Value{"max_query_selects": cty.NumberIntVal(1000000), executionTimeAttribute: cty.NumberFloatVal(3600.001)}),
			"1 year":     intervalValue(map[string]cty.Value{randomizedAttribute: cty.True}),
		}).
		WithEmptyListAttribute("grantee_all_except").
		WithImport("imported_quota").
		Build()
	importSetup := func(ctx context.Context, dbopsClient dbops.Client, clusterName *string) error {
		_, err := dbopsClient.CreateQuota(ctx, dbops.Quota{
			Name:    "imported_quota",
			KeyedBy: "ip_address",
			Intervals: []dbops.QuotaInterval{
				{Duration: 5400, Limits: map[string]uint64{"query_selects": 1000000}, MaxExecutionTime: new(3600.001)},
				{Duration: 31556952, Randomized: true},
			},
			GranteeAll: true,
		}, clusterName)
		return err
	}

	// drift changes the quota out of band, which the next plan must show as an update.
	drift := func(ctx context.Context, dbopsClient dbops.Client, clusterName *string) error {
		q, err := dbopsClient.FindQuotaByName(ctx, "service_quota", clusterName)
		if err != nil {
			return err
		}
		if q == nil {
			return fmt.Errorf("quota service_quota was not found")
		}
		q.Intervals[0].Limits["queries"] = 1
		_, err = dbopsClient.UpdateQuota(ctx, *q, clusterName)
		return err
	}

	tests := []runner.TestCase{
		// Single replica, native
		{
			Name:                  "Create and update quota in place using Native protocol on a single replica",
			ChEnv:                 map[string]string{"CONFIGFILE": "config-single.xml"},
			Protocol:              "native",
			Resource:              initial(nil),
			UpdateResource:        updated(nil),
			UpdateExpectNoReplace: true,
			ResourceName:          resourceName,
			ResourceAddress:       fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:    checkNotExists,
			CheckAttributesFunc:   checkAttributes,
		},
		{
			Name:                  "Quota changed out of band shows in plan using Native protocol on a single replica",
			ChEnv:                 map[string]string{"CONFIGFILE": "config-single.xml"},
			Protocol:              "native",
			Resource:              initial(nil),
			UpdateResource:        new(initial(nil)),
			UpdateSetupFunc:       drift,
			UpdateExpectNoReplace: true,
			ResourceName:          resourceName,
			ResourceAddress:       fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:    checkNotExists,
			CheckAttributesFunc:   checkAttributes,
		},
		{
			Name:                "Import quota by name using Native protocol on a single replica",
			ChEnv:               map[string]string{"CONFIGFILE": "config-single.xml"},
			Protocol:            "native",
			SetupFunc:           importSetup,
			Resource:            imported,
			ResourceName:        resourceName,
			ResourceAddress:     fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:  checkNotExists,
			CheckAttributesFunc: checkAttributes,
		},
		{
			Name:     "Create quota that already exists reports an import hint using Native protocol on a single replica",
			ChEnv:    map[string]string{"CONFIGFILE": "config-single.xml"},
			Protocol: "native",
			SetupFunc: func(ctx context.Context, dbopsClient dbops.Client, clusterName *string) error {
				_, err := dbopsClient.CreateQuota(ctx, dbops.Quota{Name: "service_quota"}, clusterName)
				return err
			},
			Resource:        minimal,
			ResourceName:    resourceName,
			ResourceAddress: fmt.Sprintf("%s.%s", resourceType, resourceName),
			ExpectError:     regexp.MustCompile("Import it with"),
		},
		{
			Name:            "Create quota without grantees is rejected using Native protocol on a single replica",
			ChEnv:           map[string]string{"CONFIGFILE": "config-single.xml"},
			Protocol:        "native",
			Resource:        noGrantees,
			ResourceName:    resourceName,
			ResourceAddress: fmt.Sprintf("%s.%s", resourceType, resourceName),
			ExpectError:     regexp.MustCompile(`Exactly one of these attributes must be configured`),
		},
		// Single replica, http
		{
			Name:                  "Create and update quota in place using HTTP protocol on a single replica",
			ChEnv:                 map[string]string{"CONFIGFILE": "config-single.xml"},
			Protocol:              "http",
			Resource:              initial(nil),
			UpdateResource:        &minimal,
			UpdateExpectNoReplace: true,
			ResourceName:          resourceName,
			ResourceAddress:       fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:    checkNotExists,
			CheckAttributesFunc:   checkAttributes,
		},
		// Replicated storage
		{
			Name:                  "Create and update quota in place using Native protocol on a cluster using replicated storage",
			ChEnv:                 map[string]string{"CONFIGFILE": "config-replicated.xml"},
			Protocol:              "native",
			Resource:              initial(nil),
			UpdateResource:        updated(nil),
			UpdateExpectNoReplace: true,
			ResourceName:          resourceName,
			ResourceAddress:       fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:    checkNotExists,
			CheckAttributesFunc:   checkAttributes,
		},
		// Localfile storage
		{
			Name:                  "Create and update quota in place using Native protocol on a cluster using localfile storage",
			ChEnv:                 map[string]string{"CONFIGFILE": "config-localfile.xml"},
			ClusterName:           &clusterName,
			Protocol:              "native",
			Resource:              initial(&clusterName),
			UpdateResource:        updated(&clusterName),
			UpdateExpectNoReplace: true,
			ResourceName:          resourceName,
			ResourceAddress:       fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:    checkNotExists,
			CheckAttributesFunc:   checkAttributes,
		},
		{
			Name:                  "Quota changed out of band shows in plan using HTTP protocol on a cluster using localfile storage",
			ChEnv:                 map[string]string{"CONFIGFILE": "config-localfile.xml"},
			ClusterName:           &clusterName,
			Protocol:              "http",
			Resource:              initial(&clusterName),
			UpdateResource:        new(initial(&clusterName)),
			UpdateSetupFunc:       drift,
			UpdateExpectNoReplace: true,
			ResourceName:          resourceName,
			ResourceAddress:       fmt.Sprintf("%s.%s", resourceType, resourceName),
			CheckNotExistsFunc:    checkNotExists,
			CheckAttributesFunc:   checkAttributes,
		},
	}

	runner.RunTests(t, tests)
}
