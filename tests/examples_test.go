package tests_test

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/semver"

	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/clickhouseclient"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/querybuilder"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/internal/testutils/chcontainer"
	"github.com/ClickHouse/terraform-provider-clickhousedbops/tests"
)

const (
	examplesDir = "../examples/tests"
	namePrefix  = "clickhousedbops_e2e_"
	// Leftovers older than this can't belong to a running test.
	leftoverTTL = 2 * time.Hour
	clusterName = "cluster1"
)

var namedEntities = []struct {
	table string
	drop  func(name string) querybuilder.DropQueryBuilder
}{
	{"system.users", querybuilder.NewDropUser},
	{"system.roles", querybuilder.NewDropRole},
	{"system.settings_profiles", querybuilder.NewDropSettingsProfile},
	{"system.named_collections", querybuilder.NewDropNamedCollection},
	{"system.databases", querybuilder.NewDropDatabase},
}

type policyTable struct {
	table string
	drop  func(name, database, table string) (string, error)
}

var (
	rowPolicies = policyTable{"system.row_policies", func(name, database, table string) (string, error) {
		return querybuilder.NewDropRowPolicy(name, database, table).IfExists(true).Build()
	}}
	maskingPolicies = policyTable{"system.masking_policies", func(name, database, table string) (string, error) {
		return querybuilder.NewDropMaskingPolicy(name, database, table).IfExists(true).Build()
	}}
)

var providerVersionLine = regexp.MustCompile(`(?m)^\s*version\s*=.*$`)

func TestExamples_acceptance(t *testing.T) {
	if os.Getenv("TF_ACC") != "1" {
		t.Skip("TF_ACC is not set to 1")
	}

	examples, err := os.ReadDir(examplesDir)
	if err != nil {
		t.Fatal(err)
	}

	protocol := os.Getenv("TEST_CLICKHOUSE_PROTOCOL")
	if _, ok := connections[protocol]; !ok {
		t.Fatalf("TEST_CLICKHOUSE_PROTOCOL must be native or http, got %q", protocol)
	}

	suite := examplesSuite{
		examples:  examples,
		protocol:  protocol,
		binary:    cmp.Or(os.Getenv("TEST_TERRAFORM_BINARY"), "terraform"),
		cliConfig: buildProvider(t),
	}

	if os.Getenv("TEST_UPGRADE") != "false" {
		suite.release = latestRelease(t, suite.binary)
	}

	var server chcontainer.Server
	clusterType := ""
	if os.Getenv("TEST_CLICKHOUSE_HOST") != "" {
		server = chcontainer.Start(t, "")
	} else {
		clusterType = os.Getenv("TEST_CLICKHOUSE_CLUSTER_TYPE")
		config, ok := map[string]string{"replicated": tests.ConfigReplicated, "localfile": tests.ConfigLocalfile}[clusterType]
		if !ok {
			t.Fatalf("TEST_CLICKHOUSE_CLUSTER_TYPE must be replicated or localfile, got %q", clusterType)
		}
		server = chcontainer.StartCluster(t, "", config)
	}

	suite.cloud = strings.HasSuffix(server.Host, ".clickhouse.cloud")
	suite.client = server.Client(t, "native")
	suite.policies = []policyTable{rowPolicies}
	if suite.cloud {
		suite.policies = append(suite.policies, maskingPolicies)
		suite.skipped = map[string]string{"namedcollection": "DDL named collections are only enabled on select Cloud services"}
	} else {
		suite.skipped = map[string]string{"maskingpolicy": "masking policies are only available on ClickHouse Cloud"}
	}
	dropStaleLeftovers(t, suite.client, suite.policies)
	suite.run(t, server, clusterType)
}

var connections = map[string]struct {
	secureProtocol string
	authStrategy   string
}{
	"native": {"nativesecure", "password"},
	"http":   {"https", "basicauth"},
}

type examplesSuite struct {
	examples  []os.DirEntry
	skipped   map[string]string
	protocol  string
	cloud     bool
	client    clickhouseclient.ClickhouseClient
	policies  []policyTable
	binary    string
	cliConfig string
	release   string
}

func (s examplesSuite) run(t *testing.T, server chcontainer.Server, clusterType string) {
	connection := connections[s.protocol]
	protocol, port := s.protocol, server.NativePort
	if s.protocol == "http" {
		port = server.HTTPPort
	}
	if server.Secure {
		protocol = connection.secureProtocol
	}

	for _, example := range s.examples {
		t.Run(example.Name(), func(t *testing.T) {
			if reason, ok := s.skipped[example.Name()]; ok {
				t.Skip(reason)
			}

			vars := map[string]string{
				"protocol":      protocol,
				"host":          server.Host,
				"port":          strconv.Itoa(int(port)),
				"auth_strategy": connection.authStrategy,
				"username":      server.Username,
				"password":      server.Password,
				"cloud":         strconv.FormatBool(s.cloud),
			}
			// Even in replicated setups, the database resource needs cluster_name to be set.
			if clusterType == "localfile" || (clusterType == "replicated" && example.Name() == "database") {
				vars["cluster_name"] = clusterName
			}

			passed := t.Run("e2e", func(t *testing.T) {
				tf := s.setUpExample(t, vars, example.Name())
				copyExample(t, tf.dir, example.Name())
				tf.run(t, "apply", "-auto-approve")
				tf.planIsEmpty(t)
			})

			if passed && s.release != "" {
				t.Run("upgrade", func(t *testing.T) {
					files := releasedExample(t, s.release, example.Name())

					// Examples released without name_prefix have fixed names, which the concurrent jobs on a shared Cloud service collide on.
					if s.cloud && !strings.Contains(files["vars.tf"], `variable "name_prefix"`) {
						t.Skipf("the %s examples have fixed names", s.release)
					}

					tf := s.setUpExample(t, vars, example.Name())
					for file, content := range files {
						if err := os.WriteFile(filepath.Join(tf.dir, file), []byte(content), 0o600); err != nil {
							t.Fatal(err)
						}
					}

					// An empty CLI config installs the released provider from the registry.
					released := tf
					released.cliConfig = os.DevNull
					released.run(t, "init")
					released.run(t, "apply", "-auto-approve")
					tf.planIsEmpty(t)
				})
			}
		})
	}
}

func (s examplesSuite) setUpExample(t *testing.T, vars map[string]string, example string) terraform {
	t.Helper()

	// The random part keeps concurrent runs on a shared server apart.
	prefix := fmt.Sprintf("%s%d_%s_%s_", namePrefix, time.Now().Unix(), strings.ToLower(rand.Text()[:4]), example)
	tf := newTerraform(t, s.binary, s.cliConfig, maps.Clone(vars))
	tf.vars["name_prefix"] = prefix

	// Masking policies need an existing table, which the provider doesn't manage.
	tableDatabase := ""
	if example == "maskingpolicy" {
		tableDatabase = prefix + "logs"
	}

	t.Cleanup(func() {
		tf.destroy(t)
		if tableDatabase != "" {
			if err := s.client.Exec(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS `%s`", tableDatabase)); err != nil {
				t.Error(err)
			}
		}
		left, err := leftovers(context.Background(), s.client, prefix, s.policies)
		if err != nil {
			t.Error(err)
		}
		for _, object := range left {
			t.Errorf("%s is left on the server after destroy", object.name)
		}
	})
	if tableDatabase != "" {
		for _, query := range []string{
			fmt.Sprintf("CREATE DATABASE `%s`", tableDatabase),
			fmt.Sprintf("CREATE TABLE `%s`.events (id UInt64, email String, ip String, owner String) ENGINE = MergeTree ORDER BY id", tableDatabase),
		} {
			if err := s.client.Exec(t.Context(), query); err != nil {
				t.Fatal(err)
			}
		}
	}
	return tf
}

type terraform struct {
	binary    string
	cliConfig string
	dir       string
	vars      map[string]string
}

func newTerraform(t *testing.T, binary, cliConfig string, vars map[string]string) terraform {
	return terraform{binary: binary, cliConfig: cliConfig, dir: t.TempDir(), vars: vars}
}

func (tf terraform) command(t *testing.T, args ...string) *exec.Cmd {
	cmd := exec.Command(tf.binary, append(args, "-input=false", "-no-color")...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = tf.dir, t.Output(), t.Output()
	cmd.Env = append(os.Environ(), "TF_CLI_CONFIG_FILE="+tf.cliConfig)
	for name, value := range tf.vars {
		cmd.Env = append(cmd.Env, "TF_VAR_"+name+"="+value)
	}
	return cmd
}

func (tf terraform) run(t *testing.T, args ...string) {
	t.Helper()

	if err := tf.command(t, args...).Run(); err != nil {
		t.Fatalf("%s %s: %v", tf.binary, args[0], err)
	}
}

func (tf terraform) destroy(t *testing.T) {
	if err := tf.command(t, "destroy", "-auto-approve").Run(); err != nil {
		t.Errorf("%s destroy: %v", tf.binary, err)
	}
}

func (tf terraform) planIsEmpty(t *testing.T) {
	t.Helper()

	var exitErr *exec.ExitError
	err := tf.command(t, "plan", "-detailed-exitcode").Run()
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 2 {
		t.Fatal("plan after apply isn't empty")
	}
	if err != nil {
		t.Fatalf("%s plan: %v", tf.binary, err)
	}
}

// buildProvider returns a CLI config that makes terraform use the provider built from this checkout.
func buildProvider(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	build := exec.Command("go", "build", "-o", dir, "..")
	build.Stdout, build.Stderr = t.Output(), t.Output()
	if err := build.Run(); err != nil {
		t.Fatalf("building the provider: %v", err)
	}

	config := filepath.Join(dir, "terraformrc")
	content := fmt.Sprintf("provider_installation {\n  dev_overrides {\n    \"ClickHouse/clickhousedbops\" = %q\n  }\n  direct {}\n}\n", dir)
	if err := os.WriteFile(config, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return config
}

func copyExample(t *testing.T, dir, example string) {
	t.Helper()

	src, err := os.OpenRoot(filepath.Join(examplesDir, example))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	dst, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Close() }()

	files, err := fs.Glob(src.FS(), "*.tf")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		content, err := src.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if err := dst.WriteFile(file, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// latestRelease returns the newest stable provider version in the registry binary installs from.
func latestRelease(t *testing.T, binary string) string {
	t.Helper()

	registry := "registry.terraform.io"
	if filepath.Base(binary) == "tofu" {
		registry = "registry.opentofu.org"
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://"+registry+"/v1/providers/ClickHouse/clickhousedbops/versions", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("listing provider versions in %s: %s", registry, response.Status)
	}

	var body struct {
		Versions []struct {
			Version string `json:"version"`
		} `json:"versions"`
	}
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	latest := ""
	for _, v := range body.Versions {
		version := "v" + v.Version
		if semver.IsValid(version) && semver.Prerelease(version) == "" && semver.Build(version) == "" && semver.Compare(version, latest) > 0 {
			latest = version
		}
	}
	if latest == "" {
		t.Fatalf("no stable provider version in %s", registry)
	}

	git(t, "fetch", "origin", "tag", latest)
	return latest
}

func releasedExample(t *testing.T, release, example string) map[string]string {
	t.Helper()

	path := release + ":examples/tests/" + example
	if exec.Command("git", "-C", "..", "cat-file", "-e", path).Run() != nil {
		t.Skipf("%s is not in %s", example, release)
	}

	files := map[string]string{}
	for file := range strings.FieldsSeq(git(t, "ls-tree", "--name-only", path)) {
		content := git(t, "show", path+"/"+file)
		if file == "provider.tf" {
			content = providerVersionLine.ReplaceAllString(content, "")
		}
		files[file] = content
	}
	return files
}

func git(t *testing.T, args ...string) string {
	t.Helper()

	cmd := exec.Command("git", append([]string{"-C", ".."}, args...)...)
	cmd.Stderr = t.Output()
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return string(output)
}

func dropStaleLeftovers(t *testing.T, client clickhouseclient.ClickhouseClient, policies []policyTable) {
	t.Helper()

	left, err := leftovers(t.Context(), client, namePrefix, policies)
	if err != nil {
		t.Fatal(err)
	}

	for _, object := range left {
		started, _, _ := strings.Cut(strings.TrimPrefix(object.name, namePrefix), "_")
		unix, err := strconv.ParseInt(started, 10, 64)
		if err != nil || time.Since(time.Unix(unix, 0)) < leftoverTTL {
			continue
		}
		if err := client.Exec(t.Context(), object.drop); err != nil {
			t.Fatalf("dropping leftover %s: %v", object.name, err)
		}
	}
}

type leftover struct {
	name string
	drop string
}

func leftovers(ctx context.Context, client clickhouseclient.ClickhouseClient, prefix string, policies []policyTable) ([]leftover, error) {
	var left []leftover

	for _, policy := range policies {
		err := client.Select(ctx, "SELECT short_name, database, table FROM "+policy.table, func(row clickhouseclient.Row) error {
			name, err := row.GetString("short_name")
			if err != nil || !strings.HasPrefix(name, prefix) {
				return err
			}
			database, err := row.GetString("database")
			if err != nil {
				return err
			}
			table, err := row.GetString("table")
			if err != nil {
				return err
			}
			drop, err := policy.drop(name, database, table)
			if err != nil {
				return err
			}
			left = append(left, leftover{name: name, drop: drop})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	for _, entity := range namedEntities {
		err := client.Select(ctx, "SELECT name FROM "+entity.table, func(row clickhouseclient.Row) error {
			name, err := row.GetString("name")
			if err != nil || !strings.HasPrefix(name, prefix) {
				return err
			}
			drop, err := entity.drop(name).IfExists(true).Build()
			if err != nil {
				return err
			}
			left = append(left, leftover{name: name, drop: drop})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return left, nil
}
