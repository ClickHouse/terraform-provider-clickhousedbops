package quota

import (
	"context"
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/hashicorp/terraform-plugin-framework-validators/float64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/resourcevalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/dbops"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/querybuilder"
)

//go:embed quota.md
var quotaDescription string

// maxExecutionTime is the largest execution time limit in seconds: ClickHouse keeps it as UInt64 nanoseconds.
const maxExecutionTime = 18446744073

var (
	_ resource.Resource                     = &Resource{}
	_ resource.ResourceWithConfigure        = &Resource{}
	_ resource.ResourceWithImportState      = &Resource{}
	_ resource.ResourceWithConfigValidators = &Resource{}
	_ resource.ResourceWithModifyPlan       = &Resource{}
)

// limitDescriptions describe the integer limits of an interval by quota resource type.
var limitDescriptions = map[string]string{
	"queries":                           "Maximum number of queries.",
	"query_selects":                     "Maximum number of `SELECT` queries.",
	"query_inserts":                     "Maximum number of `INSERT` queries.",
	"errors":                            "Maximum number of queries that threw an exception.",
	"result_rows":                       "Maximum number of rows returned as results.",
	"result_bytes":                      "Maximum number of bytes returned as results.",
	"read_rows":                         "Maximum number of source rows read from tables, on all servers the queries run on.",
	"read_bytes":                        "Maximum number of source bytes read from tables, on all servers the queries run on.",
	"written_bytes":                     "Maximum number of bytes written.",
	"written_rows":                      "Maximum number of rows written.",
	"failed_sequential_authentications": "Maximum number of failed authentications in a row.",
	"queries_per_normalized_hash":       "Maximum number of queries with the same normalized query hash.",
}

func NewResource() resource.Resource {
	return &Resource{}
}

type Resource struct {
	client dbops.Client
}

func (r *Resource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_quota"
}

// executionTimePlanModifier keeps the execution time in the state when ClickHouse stores the configured one the same way,
// e.g. 1.001 seconds as 1.000999999 after an import.
type executionTimePlanModifier struct{}

func (m executionTimePlanModifier) Description(_ context.Context) string {
	return "Keeps the execution time in the state when ClickHouse stores the configured one as the same nanoseconds."
}

func (m executionTimePlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m executionTimePlanModifier) PlanModifyFloat64(_ context.Context, req planmodifier.Float64Request, resp *planmodifier.Float64Response) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() || req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}
	if sameExecutionTime(req.ConfigValue.ValueFloat64(), req.StateValue.ValueFloat64()) {
		resp.PlanValue = req.StateValue
	}
}

func intervalAttributes() map[string]schema.Attribute {
	attributes := map[string]schema.Attribute{
		randomizedAttribute: schema.BoolAttribute{
			Optional:    true,
			Computed:    true,
			Default:     booldefault.StaticBool(false),
			Description: "If true, the interval starts at a random point in time instead of a multiple of its duration since the Unix epoch, so that the intervals of different keys don't end at the same time.",
		},
		executionTimeAttribute: schema.Float64Attribute{
			Optional: true,
			PlanModifiers: []planmodifier.Float64{
				executionTimePlanModifier{},
			},
			Description: fmt.Sprintf("Maximum total execution time of queries, in seconds. ClickHouse keeps it in whole nanoseconds, dropping the rest. Must be from 0 to %d.", maxExecutionTime),
			Validators: []validator.Float64{
				float64validator.Between(0, maxExecutionTime),
			},
		},
	}

	for _, limit := range dbops.QuotaCountLimits {
		description := limitDescriptions[limit]
		if version, ok := dbops.QuotaMinVersions[limit]; ok {
			description += fmt.Sprintf(" Requires ClickHouse %s or newer.", version)
		}
		attributes[limitAttribute(limit)] = schema.Int64Attribute{
			Optional:    true,
			Description: description,
			Validators: []validator.Int64{
				int64validator.AtLeast(0),
			},
		}
	}

	return attributes
}

func (r *Resource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"cluster_name": schema.StringAttribute{
				Optional:    true,
				Description: "Name of the cluster to create the resource into. If omitted, resource will be created on the replica hit by the query.\nThis field must be left null when using a ClickHouse Cloud cluster.\n",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The system-assigned ID for the quota.",
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "The name of the quota. Changing it renames the quota in place.",
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"keyed_by": schema.StringAttribute{
				Optional: true,
				Description: fmt.Sprintf(
					"What the quota counts consumption separately for. One of %s. `normalized_query_hash` requires ClickHouse %s or newer. If omitted, the quota is not keyed: one consumption is counted for everyone it applies to.",
					quotedList(querybuilder.QuotaKeys), dbops.QuotaMinVersions[dbops.QuotaKeyNormalizedQueryHash],
				),
				Validators: []validator.String{
					stringvalidator.OneOf(querybuilder.QuotaKeys...),
				},
			},
			"intervals": schema.MapNestedAttribute{
				Optional:    true,
				Description: "Intervals the quota counts consumption over, keyed by their duration: a positive integer and a unit separated by a space, for example `\"1 hour\"` or `\"90 minutes\"`. Units are `second`, `minute`, `hour`, `day`, `week`, `month`, `quarter` and `year`; use the largest unit that divides the duration, singular for 1 and plural otherwise (`\"1 hour\"`, not `\"60 minutes\"` or `\"1 hours\"`). A month is 1/12 of a year of 365.2425 days. An interval without limits only tracks consumption. A limit left out is not enforced; ClickHouse also treats a limit of 0 as no limit.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: intervalAttributes(),
				},
				Validators: []validator.Map{
					mapvalidator.SizeAtLeast(1),
					intervalKeysValidator{},
				},
			},
			"grantee_names": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "Set of user or role names the quota applies to. ClickHouse stores these as one untyped grantee list and resolves each name to a user before a role, so users and roles are not distinguished here.",
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
				},
			},
			"grantee_all_except": schema.SetAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Description: "Apply the quota to all users and roles, excluding those listed. An empty set applies to everyone with no exclusions.",
			},
		},
		MarkdownDescription: quotaDescription,
	}
}

func quotedList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = "`" + v + "`"
	}
	return strings.Join(quoted, ", ")
}

func (r *Resource) Configure(_ context.Context, req resource.ConfigureRequest, _ *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	r.client = req.ProviderData.(dbops.Client)
}

func (r *Resource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		resourcevalidator.ExactlyOneOf(
			path.MatchRoot("grantee_names"),
			path.MatchRoot("grantee_all_except"),
		),
	}
}

// versionGatedFeature is a quota key or resource type the configuration uses that older ClickHouse versions don't have.
type versionGatedFeature struct {
	name string
	path path.Path
}

func versionGatedFeatures(config Quota) []versionGatedFeature {
	features := make([]versionGatedFeature, 0)

	if _, ok := dbops.QuotaMinVersions[config.KeyedBy.ValueString()]; ok {
		features = append(features, versionGatedFeature{name: config.KeyedBy.ValueString(), path: path.Root("keyed_by")})
	}

	elements := config.Intervals.Elements()
	for _, key := range slices.Sorted(maps.Keys(elements)) {
		object, ok := elements[key].(types.Object)
		if !ok || object.IsNull() || object.IsUnknown() {
			continue
		}
		attributes := object.Attributes()
		for _, limit := range dbops.QuotaCountLimits {
			if _, gated := dbops.QuotaMinVersions[limit]; !gated {
				continue
			}
			if value, ok := attributes[limitAttribute(limit)]; ok && !value.IsNull() {
				features = append(features, versionGatedFeature{name: limit, path: path.Root("intervals").AtMapKey(key).AtName(limitAttribute(limit))})
			}
		}
	}

	return features
}

func (r *Resource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || r.client == nil {
		return
	}

	var config Quota
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Only connect to check the server version when the configuration uses a feature that needs it,
	// to avoid an unnecessary connection during plan (e.g. terraform plan -refresh=false).
	if features := versionGatedFeatures(config); len(features) > 0 {
		capabilityFlags, err := r.client.GetCapabilityFlags(ctx)
		if err != nil {
			resp.Diagnostics.AddError("Error Checking ClickHouse Capabilities", fmt.Sprintf("%+v\n", err))
			return
		}
		for _, feature := range features {
			if !capabilityFlags.QuotaFeatureSupported(feature.name) {
				resp.Diagnostics.AddAttributeError(
					feature.path,
					"Unsupported Quota Feature",
					fmt.Sprintf("%q requires ClickHouse %s or newer.", feature.name, dbops.QuotaMinVersions[feature.name]),
				)
			}
		}
		if resp.Diagnostics.HasError() {
			return
		}
	}

	// Only check replicated storage when cluster_name is set, to avoid an unnecessary
	// connection during plan (e.g. terraform plan -refresh=false with no reachable server).
	if !config.ClusterName.IsNull() {
		isReplicatedStorage, err := r.client.IsReplicatedStorage(ctx)
		if err != nil {
			resp.Diagnostics.AddWarning(
				"Could not check if service is using replicated storage",
				fmt.Sprintf("Skipping validation. If you are using replicated storage, please remove the 'cluster_name' attribute from your resource definition. Error: %+v", err),
			)
			return
		}

		if isReplicatedStorage {
			resp.Diagnostics.AddWarning(
				"Invalid configuration",
				"Your ClickHouse cluster is using Replicated storage for access objects, please remove the 'cluster_name' attribute from your Quota resource definition if you encounter any errors.",
			)
		}
	}
}

func (r *Resource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan Quota
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	quota, diags := plan.toDBOps(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreateQuota(ctx, quota, plan.ClusterName.ValueStringPointer())
	if err != nil {
		if strings.Contains(err.Error(), "already exists") {
			importID := quota.Name
			if !plan.ClusterName.IsNull() {
				importID = plan.ClusterName.ValueString() + ":" + quota.Name
			}
			resp.Diagnostics.AddError(
				"ClickHouse Quota already exists",
				fmt.Sprintf("A quota %q already exists. Import it with `terraform import <resource> %s` instead of recreating it.", quota.Name, importID),
			)
			return
		}

		resp.Diagnostics.AddError(
			"Error Creating ClickHouse Quota",
			"Could not create quota, unexpected error: "+err.Error(),
		)
		return
	}

	var state Quota
	resp.Diagnostics.Append(state.fromDBOps(created, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	state.ClusterName = plan.ClusterName
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

func (r *Resource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state Quota
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	quota, err := r.client.GetQuota(ctx, state.ID.ValueString(), state.ClusterName.ValueStringPointer())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Reading ClickHouse Quota",
			"Could not read quota, unexpected error: "+err.Error(),
		)
		return
	}

	if quota == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	prior := state
	resp.Diagnostics.Append(state.fromDBOps(quota, prior)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Resource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan Quota
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	quota, diags := plan.toDBOps(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.client.UpdateQuota(ctx, quota, plan.ClusterName.ValueStringPointer())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Updating ClickHouse Quota",
			"Could not update quota, unexpected error: "+err.Error(),
		)
		return
	}

	state := Quota{ClusterName: plan.ClusterName}
	resp.Diagnostics.Append(state.fromDBOps(updated, plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *Resource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state Quota
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteQuota(ctx, state.ID.ValueString(), state.ClusterName.ValueStringPointer())
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Deleting ClickHouse Quota",
			"Could not delete quota, unexpected error: "+err.Error(),
		)
		return
	}
}

// ImportState imports a quota by "[<cluster name>:]<quota ref>", where the ref is the name or the UUID of the quota.
func (r *Resource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	ref := req.ID
	var clusterName *string
	if cluster, rest, ok := strings.Cut(req.ID, ":"); ok {
		clusterName = &cluster
		ref = rest
	}
	if ref == "" || (clusterName != nil && *clusterName == "") {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("Expected import ID as \"<quota name or UUID>\" or \"<cluster name>:<quota name or UUID>\", got %q", req.ID),
		)
		return
	}

	var quota *dbops.Quota
	var err error
	if _, parseErr := uuid.Parse(ref); parseErr == nil {
		quota, err = r.client.GetQuota(ctx, ref, clusterName)
	} else {
		quota, err = r.client.FindQuotaByName(ctx, ref, clusterName)
	}
	if err != nil {
		resp.Diagnostics.AddError(
			"Error Reading ClickHouse Quota",
			"Could not read quota, unexpected error: "+err.Error(),
		)
		return
	}
	if quota == nil {
		resp.Diagnostics.AddError("Quota Not Found", fmt.Sprintf("Quota %q not found", ref))
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), quota.ID)...)
	if clusterName != nil {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("cluster_name"), clusterName)...)
	}
}
