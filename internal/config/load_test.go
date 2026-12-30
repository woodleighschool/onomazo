package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLoadValidConfig(t *testing.T) {
	t.Parallel()

	config, err := loadConfig(t, validConfig, map[string]string{
		"TENANT_ID":     "tenant",
		"CLIENT_ID":     "client",
		"CLIENT_SECRET": "secret:with#yaml",
		"STAFF_GROUP":   "staff-group",
	})
	if err != nil {
		t.Fatalf("load() error = %v", err)
	}

	if got, want := config.Connections["microsoft"].ClientSecret, "secret:with#yaml"; got != want {
		t.Errorf("client secret = %q, want %q", got, want)
	}
	if got, want := config.Reconcile.PollInterval.Duration, time.Minute; got != want {
		t.Errorf("poll interval = %v, want %v", got, want)
	}
	if got, want := config.State.Type, "memory"; got != want {
		t.Errorf("state type = %q, want %q", got, want)
	}
	if got, want := len(config.Programs.Rules), 1; got != want {
		t.Errorf("compiled rules = %d, want %d", got, want)
	}
	if got, want := len(config.Programs.Ranks), 1; got != want {
		t.Errorf("compiled ranks = %d, want %d", got, want)
	}
}

func TestLoadMergesOrderedConfigurationFilesBeforeEnvironmentSubstitution(t *testing.T) {
	t.Parallel()

	directory := t.TempDir()
	basePath := writeConfigFile(t, directory, "base.yaml", validConfig)
	groupsPath := writeConfigFile(t, directory, "groups.yaml", `connections:
  microsoft:
    client_id: site-client

identity:
  groups:
    staff:
      - site-staff
    students:
      - site-students
`)
	overridesPath := writeConfigFile(t, directory, "overrides.yaml", `naming:
  overrides:
    - name: excluded-site-device
      when: 'device.serial_number == "SITE-SERIAL"'
      exclude: true
`)

	config, err := load([]string{basePath, groupsPath, overridesPath}, map[string]string{
		"TENANT_ID":     "tenant",
		"CLIENT_SECRET": "secret",
	})
	if err != nil {
		t.Fatalf("load() error = %v", err)
	}

	if got, want := config.Connections["microsoft"].ClientID, "site-client"; got != want {
		t.Errorf("client ID = %q, want %q", got, want)
	}
	if got, want := config.Identity.Groups["staff"], []string{"site-staff"}; !slices.Equal(got, want) {
		t.Errorf("staff groups = %v, want %v", got, want)
	}
	if got, want := config.Identity.Groups["students"], []string{"site-students"}; !slices.Equal(got, want) {
		t.Errorf("student groups = %v, want %v", got, want)
	}
	if got, want := len(config.Naming.Overrides), 1; got != want {
		t.Fatalf("overrides = %d, want %d", got, want)
	}
	if got, want := config.Naming.Overrides[0].Name, "excluded-site-device"; got != want {
		t.Errorf("override name = %q, want %q", got, want)
	}
}

func TestLoadResolvesEnvironmentOverYAMLOverDefaults(t *testing.T) {
	t.Parallel()

	local := strings.Replace(
		validConfig,
		"version: 1",
		"version: 1\nlog_level: warn\nreconcile:\n  poll_interval: 30s",
		1,
	)
	cfg, err := loadConfig(t, local, standardEnvironment())
	if err != nil {
		t.Fatalf("load() local config error = %v", err)
	}
	if got, want := cfg.LogLevel, "warn"; got != want {
		t.Errorf("local log level = %q, want %q", got, want)
	}
	if got, want := cfg.Reconcile.PollInterval.Duration, 30*time.Second; got != want {
		t.Errorf("local poll interval = %v, want %v", got, want)
	}

	environment := standardEnvironment()
	environment["ONOMAZO_LOG_LEVEL"] = " DEBUG "
	environment["ONOMAZO_RECONCILE_POLL_INTERVAL"] = "45s"
	cfg, err = loadConfig(t, local, environment)
	if err != nil {
		t.Fatalf("load() environment override error = %v", err)
	}
	if got, want := cfg.LogLevel, "debug"; got != want {
		t.Errorf("environment log level = %q, want %q", got, want)
	}
	if got, want := cfg.Reconcile.PollInterval.Duration, 45*time.Second; got != want {
		t.Errorf("environment poll interval = %v, want %v", got, want)
	}
}

func TestLoadSupportsIntuneAndJamf(t *testing.T) {
	t.Parallel()

	contents := strings.Replace(validConfig, "    client_secret: ${CLIENT_SECRET}\n", `    client_secret: ${CLIENT_SECRET}
  jamf:
    type: jamf
    url: ${JAMF_URL}
    client_id: ${JAMF_CLIENT_ID}
    client_secret: ${JAMF_CLIENT_SECRET}

`, 1)
	contents = strings.Replace(contents, "    platforms: [macos, ios, windows]\n", `    platforms: [macos, ios, windows]
  - name: jamf
    type: jamf
    connection: jamf
    platforms: [macos, ios]

`, 1)

	config, err := loadConfig(t, contents, map[string]string{
		"TENANT_ID":          "tenant",
		"CLIENT_ID":          "client",
		"CLIENT_SECRET":      "secret",
		"STAFF_GROUP":        "staff-group",
		"JAMF_URL":           "https://example.jamfcloud.com",
		"JAMF_CLIENT_ID":     "jamf-client",
		"JAMF_CLIENT_SECRET": "jamf-secret",
	})
	if err != nil {
		t.Fatalf("load() error = %v", err)
	}
	if got, want := len(config.Devices), 2; got != want {
		t.Errorf("device sources = %d, want %d", got, want)
	}
}

func TestLoadRejectsUnknownField(t *testing.T) {
	t.Parallel()

	contents := strings.Replace(validConfig, "version: 1", "version: 1\nunknown: true", 1)
	_, err := loadConfig(t, contents, standardEnvironment())
	if err == nil {
		t.Fatal("load() error = nil, want unknown field error")
	}
	if !strings.Contains(err.Error(), `field unknown not found`) {
		t.Errorf("load() error = %q, want unknown field error", err)
	}
}

func TestLoadRejectsMissingEnvironmentVariable(t *testing.T) {
	t.Parallel()

	_, err := loadConfig(t, validConfig, map[string]string{})
	if err == nil {
		t.Fatal("load() error = nil, want missing environment error")
	}
	if got, want := err.Error(), "environment variable TENANT_ID is not set"; got != want {
		t.Errorf("load() error = %q, want %q", got, want)
	}
}

func TestLoadRejectsInlineEnvironmentInterpolation(t *testing.T) {
	t.Parallel()

	contents := strings.Replace(validConfig, "${CLIENT_ID}", "client-${CLIENT_ID}", 1)
	_, err := loadConfig(t, contents, standardEnvironment())
	if err == nil {
		t.Fatal("load() error = nil, want interpolation error")
	}
	if got, want := err.Error(), "environment placeholders must occupy an entire YAML scalar"; got != want {
		t.Errorf("load() error = %q, want %q", got, want)
	}
}

func TestLoadTypeChecksCELFields(t *testing.T) {
	t.Parallel()

	contents := strings.Replace(validConfig, "device.enrolled_at", "device.enroled_at", 1)
	_, err := loadConfig(t, contents, standardEnvironment())
	if err == nil {
		t.Fatal("load() error = nil, want CEL field error")
	}
	if !strings.Contains(err.Error(), "undefined field 'enroled_at'") {
		t.Errorf("load() error = %q, want undefined field", err)
	}
}

func TestLoadPreventsVariablesInOverrides(t *testing.T) {
	t.Parallel()

	contents := strings.Replace(validConfig, `device.serial_number == "EXAMPLE-SERIAL"`, `"role" in vars`, 1)
	_, err := loadConfig(t, contents, standardEnvironment())
	if err == nil {
		t.Fatal("load() error = nil, want undeclared vars error")
	}
	if !strings.Contains(err.Error(), "undeclared reference to 'vars'") {
		t.Errorf("load() error = %q, want undeclared vars error", err)
	}
}

func loadConfig(t *testing.T, contents string, environment map[string]string) (*Config, error) {
	t.Helper()

	path := writeConfigFile(t, t.TempDir(), "config.yaml", contents)
	return load([]string{path}, environment)
}

func writeConfigFile(t *testing.T, directory, name, contents string) string {
	t.Helper()

	path := filepath.Join(directory, name)
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func standardEnvironment() map[string]string {
	return map[string]string{
		"TENANT_ID":     "tenant",
		"CLIENT_ID":     "client",
		"CLIENT_SECRET": "secret",
		"STAFF_GROUP":   "staff-group",
	}
}

const validConfig = `version: 1

connections:
  microsoft:
    type: microsoft_graph
    tenant_id: ${TENANT_ID}
    client_id: ${CLIENT_ID}
    client_secret: ${CLIENT_SECRET}

devices:
  - name: intune
    type: intune
    connection: microsoft
    platforms: [macos, ios, windows]

identity:
  name: entra
  type: entra
  connection: microsoft
  groups:
    staff:
      - ${STAFF_GROUP}

naming:
  constraints:
    max_length: 15
    pattern: '^[A-Z0-9][A-Z0-9-]*$'
  overrides:
    - name: leave-example-device-alone
      when: 'device.serial_number == "EXAMPLE-SERIAL"'
      exclude: true
  variables:
    role:
      cases:
        - when: '"staff" in user.groups'
          value: EMP
  rules:
    - name: assigned-user
      when: 'user.present && "role" in vars && user.mail_nickname != ""'
      desired_name: '(vars["role"] + "-" + slug(user.mail_nickname)).upperAscii()'
  collisions:
    rank:
      - expression: device.enrolled_at
        order: ascending
    disambiguate:
      type: sequence
      separator: '-'
      preserve_existing: true
`

func TestConfigErrorsKeepSuppliedValuesPrivate(t *testing.T) {
	const sensitive = "sensitive-fixture-value"
	base := writeConfigFile(t, t.TempDir(), "base.yaml", validConfig)
	environment := standardEnvironment()
	environment["INPUT"] = sensitive
	for _, fragment := range []string{"version: ${INPUT}", "reconcile:\n  poll_interval: ${INPUT}"} {
		overlay := writeConfigFile(t, t.TempDir(), "overlay.yaml", fragment)
		if _, err := load([]string{base, overlay}, environment); err == nil || strings.Contains(err.Error(), "sensiti") || !strings.Contains(err.Error(), "INPUT") {
			t.Errorf("unsafe placeholder error: %v", err)
		}
	}
	environment["ONOMAZO_RECONCILE_POLL_INTERVAL"] = sensitive
	if _, err := load([]string{base}, environment); err == nil || strings.Contains(err.Error(), "sensiti") || !strings.Contains(err.Error(), "PollInterval") {
		t.Errorf("unsafe override error: %v", err)
	}
}

func TestLoadRejectsAmbiguousOverlay(t *testing.T) {
	base := writeConfigFile(t, t.TempDir(), "base.yaml", validConfig)
	for _, fragment := range []string{"log_level: info\nlog_level: debug", "log_level: info\n---\nlog_level: debug"} {
		overlay := writeConfigFile(t, t.TempDir(), "overlay.yaml", fragment)
		if _, err := load([]string{base, overlay}, standardEnvironment()); err == nil {
			t.Errorf("accepted ambiguous overlay: %s", fragment)
		}
	}
}

func TestReconcileLimits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	base := writeConfigFile(t, dir, "base.yaml", validConfig)
	cfg, err := load([]string{base}, standardEnvironment())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Reconcile.Concurrency != 4 || cfg.Reconcile.RenameMaxAttempts != 3 {
		t.Fatalf("unexpected defaults: %+v", cfg.Reconcile)
	}
	for _, key := range []string{"concurrency", "rename_max_attempts"} {
		name := "ONOMAZO_RECONCILE_" + strings.ToUpper(key)
		zero := writeConfigFile(t, dir, key+".yaml", "reconcile:\n  "+key+": 0\n")
		paths := []string{base, zero}
		if _, err := load(paths, standardEnvironment()); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("accepted zero %s from YAML: %v", key, err)
		}
		env := standardEnvironment()
		env[name] = "2"
		if _, err := load(paths, env); err != nil {
			t.Errorf("environment did not take precedence: %v", err)
		}
		env[name] = "0"
		if _, err := load([]string{base}, env); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("accepted zero %s from environment: %v", key, err)
		}
	}
}

func TestNullOverlayDoesNotResetInterval(t *testing.T) {
	t.Parallel()
	base := writeConfigFile(t, t.TempDir(), "base.yaml", validConfig)
	overlay := writeConfigFile(t, t.TempDir(), "overlay.yaml", "reconcile:\n  poll_interval: null\n")
	if _, err := load([]string{base, overlay}, standardEnvironment()); err == nil || !strings.Contains(err.Error(), "poll_interval") {
		t.Fatalf("null poll interval: %v", err)
	}
}

func TestRejectsNullListItem(t *testing.T) {
	t.Parallel()
	data := strings.Replace(validConfig, "[macos, ios, windows]", "[macos, null, ios, windows]", 1)
	path := writeConfigFile(t, t.TempDir(), "policy.yaml", data)
	if _, err := load([]string{path}, standardEnvironment()); err == nil || !strings.Contains(err.Error(), "list item") {
		t.Fatalf("null list item: %v", err)
	}
}
