package querybuilder

import (
	"strings"

	"github.com/pingcap/errors"
)

const (
	resourceTypeDatabase        = "DATABASE"
	resourceTypeRole            = "ROLE"
	resourceTypeUser            = "USER"
	resourceTypeSettingsProfile = "SETTINGS PROFILE"
	resourceTypeNamedCollection = "NAMED COLLECTION"
	resourceTypeQuota           = "QUOTA"
)

type DropQueryBuilder interface {
	QueryBuilder
	WithCluster(clusterName *string) DropQueryBuilder
	IfExists(ifExists bool) DropQueryBuilder
}

type dropQueryBuilder struct {
	resourceTypeName string
	resourceName     string
	clusterName      *string
	ifExists         bool
}

func NewDropRole(resourceName string) DropQueryBuilder {
	return newDrop(resourceTypeRole, resourceName)
}

func NewDropDatabase(resourceName string) DropQueryBuilder {
	return newDrop(resourceTypeDatabase, resourceName)
}

func NewDropUser(resourceName string) DropQueryBuilder {
	return newDrop(resourceTypeUser, resourceName)
}

func NewDropSettingsProfile(resourceName string) DropQueryBuilder {
	return newDrop(resourceTypeSettingsProfile, resourceName)
}

func NewDropNamedCollection(resourceName string) DropQueryBuilder {
	return newDrop(resourceTypeNamedCollection, resourceName)
}

func NewDropQuota(resourceName string) DropQueryBuilder {
	return newDrop(resourceTypeQuota, resourceName)
}

func (q *dropQueryBuilder) WithCluster(clusterName *string) DropQueryBuilder {
	q.clusterName = clusterName
	return q
}

func (q *dropQueryBuilder) IfExists(ifExists bool) DropQueryBuilder {
	q.ifExists = ifExists
	return q
}

func newDrop(resourceTypeName string, resourceName string) DropQueryBuilder {
	return &dropQueryBuilder{
		resourceTypeName: resourceTypeName,
		resourceName:     resourceName,
	}
}

func (q *dropQueryBuilder) Build() (string, error) {
	if q.resourceName == "" {
		return "", errors.New("resourceName cannot be empty for CREATE and DROP queries")
	}

	tokens := []string{
		"DROP",
		q.resourceTypeName,
	}

	if q.ifExists {
		tokens = append(tokens, "IF", "EXISTS")
	}

	tokens = append(tokens, backtick(q.resourceName))

	if q.clusterName != nil {
		tokens = append(tokens, "ON", "CLUSTER", quote(*q.clusterName))
	}

	return strings.Join(tokens, " ") + ";", nil
}
