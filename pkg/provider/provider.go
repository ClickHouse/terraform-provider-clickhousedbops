package provider

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	tfresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/clickhouseclient"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/dbops"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/project"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/database"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/grantprivilege"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/grantrole"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/maskingpolicy"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/namedcollection"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/role"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/rowpolicy"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/setting"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/settingsprofile"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/settingsprofileassociation"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/pkg/resource/user"
)

const (
	protocolNative       = "native"
	protocolNativeSecure = "nativesecure"
	protocolHTTP         = "http"
	protocolHTTPS        = "https"

	authStrategyPassword  = "password"
	authStrategyBasicAuth = "basicauth"
	authStrategyJWT       = "jwt"

	defaultQueryTimeout = 300 * time.Second

	envPassword = "CLICKHOUSEDBOPS_PASSWORD" //nolint:gosec // G101: an environment variable name, not a credential.
	envJWT      = "CLICKHOUSEDBOPS_JWT"      //nolint:gosec // G101: an environment variable name, not a credential.
)

var (
	availableProtocols      = []string{protocolNative, protocolNativeSecure, protocolHTTP, protocolHTTPS}
	availableAuthStrategies = []string{authStrategyPassword, authStrategyBasicAuth, authStrategyJWT}
)

// Ensure Provider satisfies various provider interfaces.
var _ provider.Provider = &Provider{}

// Provider defines the provider implementation.
type Provider struct{}

func (p *Provider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "clickhousedbops"
	resp.Version = project.Version()
}

func (p *Provider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Attributes: map[string]schema.Attribute{
			"protocol": schema.StringAttribute{
				Required:    true,
				Description: fmt.Sprintf("The protocol to use to connect to clickhouse instance. Valid options are: %s", strings.Join(availableProtocols, ", ")),
				Validators: []validator.String{
					stringvalidator.OneOf(availableProtocols...),
				},
			},
			"host": schema.StringAttribute{
				Required:    true,
				Description: "The hostname to use to connect to the clickhouse instance",
			},
			"port": schema.Int32Attribute{
				Required:    true,
				Description: "The port to use to connect to the clickhouse instance",
			},
			"auth_config": schema.SingleNestedAttribute{
				Attributes: map[string]schema.Attribute{
					"strategy": schema.StringAttribute{
						Required:    true,
						Description: fmt.Sprintf("The authentication method to use. Use %q with the native protocols, %q with the HTTP protocols, or %q with the nativesecure and https protocols.", authStrategyPassword, authStrategyBasicAuth, authStrategyJWT),
						Validators: []validator.String{
							stringvalidator.OneOf(availableAuthStrategies...),
						},
					},
					"username": schema.StringAttribute{
						Optional:    true,
						Description: fmt.Sprintf("The username to use to authenticate to ClickHouse. Required for the %q and %q strategies; not allowed with %q, where the user comes from the token.", authStrategyPassword, authStrategyBasicAuth, authStrategyJWT),
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
						},
					},
					"password": schema.StringAttribute{
						Optional:    true,
						Sensitive:   true,
						Description: "The password to use to authenticate to ClickHouse. Alternatively, can be configured using the `CLICKHOUSEDBOPS_PASSWORD` environment variable.",
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
						},
					},
					"jwt": schema.StringAttribute{
						Optional:    true,
						Sensitive:   true,
						Description: fmt.Sprintf("The JSON Web Token to authenticate to ClickHouse with when using the %q strategy. Alternatively, can be configured using the `%s` environment variable.", authStrategyJWT, envJWT),
						Validators: []validator.String{
							stringvalidator.LengthAtLeast(1),
						},
					},
				},
				Required:    true,
				Description: "Authentication configuration",
			},
			"tls_config": schema.SingleNestedAttribute{
				Attributes: map[string]schema.Attribute{
					"insecure_skip_verify": schema.BoolAttribute{
						Optional:    true,
						Description: "Skip TLS cert verification when using the https protocol. This is insecure!",
					},
					"ca_cert": schema.StringAttribute{
						Optional:    true,
						Sensitive:   true,
						Description: "PEM-encoded CA certificate to use for TLS verification. When specified, only this CA will be trusted for server certificate validation.",
					},
					"server_name": schema.StringAttribute{
						Optional:    true,
						Description: "Hostname to use for TLS SNI and certificate validation, if different from `host`. Useful when connecting through a tunnel or port-forward that resolves `host` to a different address but the server certificate is still issued for the original hostname.",
					},
				},
				Optional:    true,
				Description: "TLS configuration options",
			},
			"read_after_write_timeout": schema.Int64Attribute{
				Optional:    true,
				Description: "Timeout in seconds for read-after-write verification of created resources. ClickHouse Cloud services with multiple replicas may need higher values due to replication lag. Defaults to 30.",
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
			"dial_timeout": schema.Int64Attribute{
				Optional:    true,
				Description: "Timeout in seconds for establishing connections to ClickHouse. Useful when the ClickHouse instance takes time to start up from an idle state.",
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
			"query_timeout": schema.Int64Attribute{
				Optional:    true,
				Description: "Timeout in seconds for each query ran against ClickHouse. Defaults to 300.",
				Validators: []validator.Int64{
					int64validator.AtLeast(1),
				},
			},
		},
	}
}

// buildTLSConfig builds a *tls.Config from the provider's tls_config block.
func buildTLSConfig(cfg *TLSConfig) (*tls.Config, error) {
	tlsConfig := &tls.Config{} //nolint:gosec

	if cfg == nil {
		return tlsConfig, nil
	}

	if !cfg.InsecureSkipVerify.IsNull() {
		tlsConfig.InsecureSkipVerify = cfg.InsecureSkipVerify.ValueBool()
	}

	if !cfg.CACert.IsNull() && cfg.CACert.ValueString() != "" {
		caCertPool := x509.NewCertPool()
		if !caCertPool.AppendCertsFromPEM([]byte(cfg.CACert.ValueString())) {
			return nil, errors.New("failed to parse ca_cert as PEM-encoded certificate")
		}
		tlsConfig.RootCAs = caCertPool
	}

	if !cfg.ServerName.IsNull() && cfg.ServerName.ValueString() != "" {
		tlsConfig.ServerName = cfg.ServerName.ValueString()
	}

	return tlsConfig, nil
}

// fromConfigOrEnv returns the configured value, or the envVar environment variable when it is unset.
func fromConfigOrEnv(configured types.String, envVar string) string {
	if !configured.IsNull() {
		return configured.ValueString()
	}

	return os.Getenv(envVar)
}

// unsupportedStrategyMessage describes an auth strategy the protocol does not support, listing the ones it does.
func unsupportedStrategyMessage(strategy, protocol string) string {
	var supported []string
	switch protocol {
	case protocolNative:
		supported = []string{authStrategyPassword}
	case protocolNativeSecure:
		supported = []string{authStrategyPassword, authStrategyJWT}
	case protocolHTTP:
		supported = []string{authStrategyBasicAuth}
	case protocolHTTPS:
		supported = []string{authStrategyBasicAuth, authStrategyJWT}
	}

	quoted := make([]string, len(supported))
	for i, s := range supported {
		quoted[i] = fmt.Sprintf("%q", s)
	}

	return fmt.Sprintf("invalid authentication strategy %q. %s protocol only supports %s", strategy, protocol, strings.Join(quoted, " and "))
}

// jwtAuthFromConfig builds the JWT auth for the jwt strategy, rejecting credentials that only apply to the other strategies.
func jwtAuthFromConfig(cfg AuthConfig) (*clickhouseclient.JWTAuth, []string) {
	var errs []string
	if !cfg.Username.IsNull() {
		errs = append(errs, fmt.Sprintf("username must not be set with the %q strategy, the user comes from the token", authStrategyJWT))
	}
	if !cfg.Password.IsNull() {
		errs = append(errs, fmt.Sprintf("password must not be set with the %q strategy", authStrategyJWT))
	}

	auth := &clickhouseclient.JWTAuth{Token: fromConfigOrEnv(cfg.JWT, envJWT)}
	if valid, validationErrs := auth.ValidateConfig(); !valid {
		errs = append(errs, validationErrs...)
	}

	return auth, errs
}

func (p *Provider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data Model
	var err error

	if !req.Config.Raw.IsFullyKnown() {
		if req.ClientCapabilities.DeferralAllowed {
			resp.Deferred = &provider.Deferred{Reason: provider.DeferredReasonProviderConfigUnknown}
			return
		}

		// Terraform configures the provider again with known values before apply.
		var dbopsClient dbops.Client
		dbopsClient, err = dbops.NewClient(clickhouseclient.NewUnknownConfigClient())
		if err != nil {
			resp.Diagnostics.AddError("error initializing dbops client", fmt.Sprintf("%+v\n", err))
			return
		}

		resp.ResourceData = dbopsClient
		resp.DataSourceData = dbopsClient
		return
	}

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)

	if resp.Diagnostics.HasError() {
		return
	}

	var dialTimeout time.Duration
	if !data.DialTimeout.IsNull() {
		dialTimeout = time.Duration(data.DialTimeout.ValueInt64()) * time.Second
	}

	queryTimeout := defaultQueryTimeout
	if !data.QueryTimeout.IsNull() {
		queryTimeout = time.Duration(data.QueryTimeout.ValueInt64()) * time.Second
	}

	var clickhouseClient clickhouseclient.ClickhouseClient
	{
		switch data.Protocol.ValueString() {
		case protocolNative:
			fallthrough
		case protocolNativeSecure:
			var auth *clickhouseclient.UserPasswordAuth
			var jwtAuth *clickhouseclient.JWTAuth
			switch data.AuthConfig.Strategy.ValueString() {
			case authStrategyPassword:
				auth = &clickhouseclient.UserPasswordAuth{
					Username: data.AuthConfig.Username.ValueString(),
					Password: fromConfigOrEnv(data.AuthConfig.Password, envPassword),
				}

				valid, errorStrings := auth.ValidateConfig()
				if !valid {
					resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("invalid authentication strategy configuration. %s", strings.Join(errorStrings, ", ")))
				}
			case authStrategyJWT:
				if data.Protocol.ValueString() != protocolNativeSecure {
					resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("the %q authentication strategy requires the %q protocol", authStrategyJWT, protocolNativeSecure))
					return
				}

				var errs []string
				jwtAuth, errs = jwtAuthFromConfig(data.AuthConfig)
				if len(errs) > 0 {
					resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("invalid authentication strategy configuration. %s", strings.Join(errs, ", ")))
					return
				}
			default:
				resp.Diagnostics.AddError("invalid configuration", unsupportedStrategyMessage(data.AuthConfig.Strategy.ValueString(), data.Protocol.ValueString()))
				return
			}

			var port uint16
			{
				if !data.Port.IsUnknown() {
					portVal := data.Port.ValueInt32()
					if portVal <= 0 || portVal > 65535 {
						resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("invalid port %s.", data.Port.String()))
						return
					}

					port = uint16(portVal)
				}
			}

			var nativeTLSConfig *tls.Config
			if data.Protocol.ValueString() == protocolNativeSecure {
				var tlsErr error
				nativeTLSConfig, tlsErr = buildTLSConfig(data.TLSConfig)
				if tlsErr != nil {
					resp.Diagnostics.AddError("invalid configuration", tlsErr.Error())
					return
				}
			}

			nativeConfig := clickhouseclient.NativeClientConfig{
				Host:             data.Host.ValueString(),
				Port:             port,
				UserPasswordAuth: auth,
				JWTAuth:          jwtAuth,
				TLSConfig:        nativeTLSConfig,
			}

			nativeConfig.DialTimeout = dialTimeout
			nativeConfig.QueryTimeout = queryTimeout
			clickhouseClient, err = clickhouseclient.NewNativeClient(nativeConfig)
		case protocolHTTP:
			fallthrough
		case protocolHTTPS:
			var auth *clickhouseclient.BasicAuth
			var jwtAuth *clickhouseclient.JWTAuth
			switch data.AuthConfig.Strategy.ValueString() {
			case authStrategyBasicAuth:
				auth = &clickhouseclient.BasicAuth{
					Username: data.AuthConfig.Username.ValueString(),
					Password: fromConfigOrEnv(data.AuthConfig.Password, envPassword),
				}

				valid, errorStrings := auth.ValidateConfig()
				if !valid {
					resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("invalid authentication strategy configuration. %s", strings.Join(errorStrings, ", ")))
				}
			case authStrategyJWT:
				if data.Protocol.ValueString() != protocolHTTPS {
					resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("the %q authentication strategy requires the %q protocol", authStrategyJWT, protocolHTTPS))
					return
				}

				var errs []string
				jwtAuth, errs = jwtAuthFromConfig(data.AuthConfig)
				if len(errs) > 0 {
					resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("invalid authentication strategy configuration. %s", strings.Join(errs, ", ")))
					return
				}
			default:
				resp.Diagnostics.AddError("invalid configuration", unsupportedStrategyMessage(data.AuthConfig.Strategy.ValueString(), data.Protocol.ValueString()))
				return
			}

			var port uint16
			{
				if !data.Port.IsUnknown() {
					portVal := data.Port.ValueInt32()
					if portVal <= 0 || portVal > 65535 {
						resp.Diagnostics.AddError("invalid configuration", fmt.Sprintf("invalid port %s.", data.Port.String()))
						return
					}

					port = uint16(portVal)
				}
			}

			var tlsConfig *tls.Config
			protocol := "http"
			if data.Protocol.ValueString() == protocolHTTPS {
				protocol = "https"
				var tlsErr error
				tlsConfig, tlsErr = buildTLSConfig(data.TLSConfig)
				if tlsErr != nil {
					resp.Diagnostics.AddError("invalid configuration", tlsErr.Error())
					return
				}
			}

			httpConfig := clickhouseclient.HTTPClientConfig{
				Protocol:  protocol,
				Host:      data.Host.ValueString(),
				Port:      port,
				BasicAuth: auth,
				JWTAuth:   jwtAuth,
				TLSConfig: tlsConfig,
			}

			httpConfig.DialTimeout = dialTimeout
			httpConfig.QueryTimeout = queryTimeout
			clickhouseClient, err = clickhouseclient.NewHTTPClient(httpConfig)
		}
	}

	if err != nil {
		resp.Diagnostics.AddError("error initializing clickhouse client", fmt.Sprintf("%+v\n", err))
		return
	}

	var dbopsOpts []dbops.ClientOption
	if !data.ReadAfterWriteTimeout.IsNull() {
		dbopsOpts = append(dbopsOpts, dbops.WithReadAfterWriteTimeout(time.Duration(data.ReadAfterWriteTimeout.ValueInt64())*time.Second))
	}

	dbopsClient, err := dbops.NewClient(clickhouseClient, dbopsOpts...)
	if err != nil {
		resp.Diagnostics.AddError("error initializing dbops client", fmt.Sprintf("%+v\n", err))
		return
	}

	resp.ResourceData = dbopsClient
	resp.DataSourceData = dbopsClient
}

func (p *Provider) Resources(ctx context.Context) []func() tfresource.Resource {
	return []func() tfresource.Resource{
		database.NewResource,
		role.NewResource,
		user.NewResource,
		grantrole.NewResource,
		grantprivilege.NewResource,
		maskingpolicy.NewResource,
		settingsprofile.NewResource,
		setting.NewResource,
		settingsprofileassociation.NewResource,
		rowpolicy.NewResource,
		namedcollection.NewResource,
	}
}

func (p *Provider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{}
}

func New() func() provider.Provider {
	return func() provider.Provider {
		return &Provider{}
	}
}
