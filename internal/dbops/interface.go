package dbops

import (
	"context"
	"time"
)

type Client interface {
	CreateDatabase(ctx context.Context, database Database, clusterName *string) (*Database, error)
	GetDatabase(ctx context.Context, database *Database, clusterName *string) (*Database, error)
	DeleteDatabase(ctx context.Context, database Database, clusterName *string) error
	CheckDatabaseReplicas(ctx context.Context, name string, clusterName string) error

	CreateRole(ctx context.Context, role Role, clusterName *string) (*Role, error)
	GetRole(ctx context.Context, id string, clusterName *string) (*Role, error)
	DeleteRole(ctx context.Context, id string, clusterName *string) error
	FindRoleByName(ctx context.Context, name string, clusterName *string) (*Role, error)
	UpdateRole(ctx context.Context, role Role, clusterName *string) (*Role, error)

	CreateUser(ctx context.Context, user User, clusterName *string) (*User, error)
	GetUser(ctx context.Context, id string, clusterName *string) (*User, error)
	DeleteUser(ctx context.Context, id string, clusterName *string) error
	FindUserByName(ctx context.Context, name string, clusterName *string) (*User, error)
	UpdateUser(ctx context.Context, user User, clusterName *string) (*User, error)

	GrantRole(ctx context.Context, grantRole GrantRole, clusterName *string) (*GrantRole, error)
	GetGrantRole(ctx context.Context, grantedRoleName string, granteeUserName *string, granteeRoleName *string, clusterName *string) (*GrantRole, error)
	RevokeGrantRole(ctx context.Context, grantedRoleName string, granteeUserName *string, granteeRoleName *string, clusterName *string) error

	GrantPrivilege(ctx context.Context, grantPrivilege GrantPrivilege, clusterName *string) (*GrantPrivilege, error)
	GetGrantPrivilege(ctx context.Context, grantPrivilege *GrantPrivilege, clusterName *string, allowCached bool) (*GrantPrivilege, error)
	RevokeGrantPrivilege(ctx context.Context, grantPrivilege GrantPrivilege, clusterName *string) error
	GetAllGrantsForGrantee(ctx context.Context, granteeUsername *string, granteeRoleName *string, clusterName *string) ([]GrantPrivilege, error)

	CreateRowPolicy(ctx context.Context, rp RowPolicy, clusterName *string) (*RowPolicy, error)
	GetRowPolicy(ctx context.Context, rp *RowPolicy, clusterName *string) (*RowPolicy, error)
	GetRowPolicyByID(ctx context.Context, id string, clusterName *string) (*RowPolicy, error)
	UpdateRowPolicy(ctx context.Context, rp RowPolicy, clusterName *string) (*RowPolicy, error)
	DeleteRowPolicy(ctx context.Context, id string, clusterName *string) error

	CreateQuota(ctx context.Context, quota Quota, clusterName *string) (*Quota, error)
	GetQuota(ctx context.Context, id string, clusterName *string) (*Quota, error)
	FindQuotaByName(ctx context.Context, name string, clusterName *string) (*Quota, error)
	UpdateQuota(ctx context.Context, quota Quota, clusterName *string) (*Quota, error)
	DeleteQuota(ctx context.Context, id string, clusterName *string) error

	CreateSettingsProfile(ctx context.Context, profile SettingsProfile, clusterName *string) (*SettingsProfile, error)
	GetSettingsProfile(ctx context.Context, id string, clusterName *string) (*SettingsProfile, error)
	DeleteSettingsProfile(ctx context.Context, id string, clusterName *string) error
	UpdateSettingsProfile(ctx context.Context, settingsProfile SettingsProfile, clusterName *string) (*SettingsProfile, error)
	FindSettingsProfileByName(ctx context.Context, name string, clusterName *string) (*SettingsProfile, error)
	AssociateSettingsProfile(ctx context.Context, id string, roleId *string, userId *string, clusterName *string) error
	DisassociateSettingsProfile(ctx context.Context, id string, roleId *string, userId *string, clusterName *string) error

	CreateMaskingPolicy(ctx context.Context, maskingPolicy MaskingPolicy) (*MaskingPolicy, error)
	GetMaskingPolicy(ctx context.Context, maskingPolicy *MaskingPolicy) (*MaskingPolicy, error)
	GetMaskingPolicyByID(ctx context.Context, id string) (*MaskingPolicy, error)
	UpdateMaskingPolicy(ctx context.Context, maskingPolicy MaskingPolicy) (*MaskingPolicy, error)
	DeleteMaskingPolicy(ctx context.Context, id string) error

	CreateNamedCollection(ctx context.Context, collection NamedCollection, clusterName *string) (*NamedCollection, error)
	GetNamedCollection(ctx context.Context, name string, clusterName *string) (*NamedCollection, error)
	UpdateNamedCollection(ctx context.Context, collection NamedCollection, deleteKeys []string, clusterName *string) error
	DeleteNamedCollection(ctx context.Context, name string, clusterName *string) error

	CreateSetting(ctx context.Context, settingsProfileID string, setting Setting, clusterName *string, timeout time.Duration) (*Setting, error)
	GetSetting(ctx context.Context, settingsProfileID string, name string, clusterName *string) (*Setting, error)
	DeleteSetting(ctx context.Context, settingsProfileID string, name string, clusterName *string) error

	IsReplicatedStorage(ctx context.Context) (bool, error)
	IsNamedCollectionsStorageReplicated(ctx context.Context) (bool, error)
	GetCapabilityFlags(ctx context.Context) (CapabilityFlags, error)
	NormalizeExpression(ctx context.Context, expression string) (string, error)
}
