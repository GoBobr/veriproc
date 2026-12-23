// Package docs_test verifies that the operator documentation stays in sync
// with the implementation: every documented auth config key and CLI command
// must exist in the code, and the example access profile printed in the docs
// must load successfully.
package docs_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gobobr/veriproc/internal/accessprofile"
	"github.com/gobobr/veriproc/internal/config"
	"github.com/gobobr/veriproc/internal/console"
	"github.com/gobobr/veriproc/internal/stations"
)

func readDoc(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("docs", name))
	if err != nil {
		t.Fatalf("read doc: %v", err)
	}
	return string(b)
}

// TestDocumentedProfileExampleLoads extracts the example access profile from
// the configuration reference and asserts it parses.
func TestDocumentedProfileExampleLoads(t *testing.T) {
	doc := readDoc(t, "05-configuration.md")

	// The example block is fenced with ``` and contains the profile marker.
	start := strings.Index(doc, "# access.profile")
	if start < 0 {
		t.Fatal("example profile marker not found in 05-configuration.md")
	}
	open := strings.LastIndex(doc[:start], "```")
	close := strings.Index(doc[start:], "```")
	if open < 0 || close < 0 {
		t.Fatal("example profile code fence not found")
	}
	block := doc[open+3 : start+close]
	// The doc uses ellipses for token tails; substitute valid tokens.
	block = strings.ReplaceAll(block, "6f1c…", "6f1c0d1e2f3a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4")
	block = strings.ReplaceAll(block, "93ab…", "93ab0d1e2f3a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8f90a1b2c3d4")

	p, err := accessprofile.Parse([]byte(block))
	if err != nil {
		t.Fatalf("documented example profile does not load: %v", err)
	}
	if p.Len() != 2 {
		t.Errorf("example profile entries = %d, want 2", p.Len())
	}
	if _, ok := p.Subject("alice"); !ok {
		t.Error("example profile missing subject alice")
	}
	if _, ok := p.Subject("bob"); !ok {
		t.Error("example profile missing subject bob")
	}
}

// TestDocumentedAuthConfigKeysExist asserts every auth key named in the docs
// is a real config field.
func TestDocumentedAuthConfigKeysExist(t *testing.T) {
	daemonDoc := readDoc(t, "05-configuration.md")
	consoleDoc := readDoc(t, "10-web-console.md")

	// Daemon keys: check they appear in the daemon config struct tags.
	daemonKeys := []string{
		"auth.profile_path",
		"auth.allow_unauthenticated_readers",
		"auth.quota_per_minute",
	}
	cfgSrc := readSource(t, "internal/config/config.go")
	for _, key := range daemonKeys {
		if !strings.Contains(daemonDoc, key) {
			t.Errorf("daemon doc missing key %q", key)
		}
		field := strings.TrimPrefix(key, "auth.")
		if !strings.Contains(cfgSrc, "`yaml:\""+field+"\"`") {
			t.Errorf("daemon config has no yaml tag for documented key %q", key)
		}
	}

	// Console keys.
	consoleKeys := []string{"auth.profile_path", "auth.allow_anonymous_browsing"}
	consoleSrc := readSource(t, "internal/console/config.go")
	for _, key := range consoleKeys {
		if !strings.Contains(consoleDoc, key) {
			t.Errorf("console doc missing key %q", key)
		}
		field := strings.TrimPrefix(key, "auth.")
		if !strings.Contains(consoleSrc, "`yaml:\""+field+"\"`") {
			t.Errorf("console config has no yaml tag for documented key %q", key)
		}
	}

	// The documented keys must exist on the config structs (compile-time).
	var dc config.Config
	_ = dc.Auth.ProfilePath
	_ = dc.Auth.AllowUnauthenticatedReaders
	_ = dc.Auth.QuotaPerMinute
	var cc console.Config
	_ = cc.Auth.ProfilePath
	_ = cc.Auth.AllowAnonymousBrowsing
}

// TestDocumentedCLIUsersCommandsExist asserts the documented `users`
// subcommands are wired in the CLI.
func TestDocumentedCLIUsersCommandsExist(t *testing.T) {
	cliDoc := readDoc(t, "08-cli.md")
	usersSrc := readSource(t, "cmd/veriproc/users.go")
	mainSrc := readSource(t, "cmd/veriproc/main.go")

	for _, cmd := range []string{"users list", "users add", "users revoke"} {
		if !strings.Contains(cliDoc, "`"+cmd+"`") && !strings.Contains(cliDoc, cmd) {
			t.Errorf("CLI doc missing command %q", cmd)
		}
	}
	// The dispatch and subcommand handlers exist.
	if !strings.Contains(mainSrc, `"users"`) {
		t.Error("CLI dispatch does not wire the users subcommand")
	}
	for _, sub := range []string{`"list"`, `"add"`, `"revoke"`} {
		if !strings.Contains(usersSrc, sub) {
			t.Errorf("users.go missing subcommand %s", sub)
		}
	}
	// The operator gate message documented in the docs matches the code.
	if !strings.Contains(usersSrc, "operator access is required") {
		t.Error("users.go missing the documented operator-gate message")
	}
}

// TestDocumentedRejectionMessagesMatch asserts the 401/403 messages named in
// the REST doc exist in the middleware.
func TestDocumentedRejectionMessagesMatch(t *testing.T) {
	doc := readDoc(t, "09-rest-api.md")
	mw := readSource(t, "internal/httpapi/auth_middleware.go")

	for _, name := range []string{"missingCredentialMessage", "invalidCredentialMessage", "insufficientRoleMessage"} {
		if !strings.Contains(doc, name) {
			t.Errorf("REST doc missing %s", name)
		}
		if !strings.Contains(mw, name) {
			t.Errorf("auth middleware missing %s", name)
		}
	}
	// Roles documented for the API match the implementation.
	if !regexp.MustCompile(`\breader\b`).MatchString(doc) {
		t.Error("REST doc does not document the reader role")
	}
}

func readSource(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", rel))
	if err != nil {
		t.Fatalf("read source %s: %v", rel, err)
	}
	return string(b)
}

// TestDocumentedTriggerConfigurationLoads extracts the triggers example from
// the stations guide and asserts it validates as part of a station definition.
func TestDocumentedTriggerConfigurationLoads(t *testing.T) {
	doc := readDoc(t, "06-stations.md")
	section := strings.Index(doc, "### Schedule triggers")
	if section < 0 {
		t.Fatal("Schedule triggers section not found in 06-stations.md")
	}
	rest := doc[section:]
	open := strings.Index(rest, "```yaml")
	if open < 0 {
		t.Fatal("trigger example code fence not found")
	}
	rest = rest[open+len("```yaml"):]
	close := strings.Index(rest, "```")
	if close < 0 {
		t.Fatal("trigger example code fence not closed")
	}
	block := strings.TrimSpace(rest[:close])
	stationYAML := "station_id: watcher\nstation_name: watcher\nschema_version: veriproc.station/v1\njoborder:\n  format: none\n" + block
	path := filepath.Join(t.TempDir(), "station.yaml")
	if err := os.WriteFile(path, []byte(stationYAML), 0o600); err != nil {
		t.Fatalf("write temp station: %v", err)
	}
	def, err := stations.ReadDefinition(path, map[string]string{})
	if err != nil {
		t.Fatalf("documented trigger example does not parse: %v", err)
	}
	if len(def.Triggers) == 0 {
		t.Fatal("documented trigger example produced no triggers")
	}
	if _, err := stations.SpecFromDefinition(def); err != nil {
		t.Fatalf("documented trigger example does not validate: %v", err)
	}
}

func TestDocumentedRetentionConfigurationLoads(t *testing.T) {
	doc := readDoc(t, "05-configuration.md")
	section := strings.Index(doc, "### Scoped retention")
	if section < 0 {
		t.Fatal("Scoped retention section not found in 05-configuration.md")
	}
	rest := doc[section:]
	open := strings.Index(rest, "```yaml")
	if open < 0 {
		t.Fatal("retention example code fence not found")
	}
	rest = rest[open+len("```yaml"):]
	close := strings.Index(rest, "```")
	if close < 0 {
		t.Fatal("retention example code fence not closed")
	}
	block := strings.TrimSpace(rest[:close])
	path := filepath.Join(t.TempDir(), "instance.yaml")
	if err := os.WriteFile(path, []byte("instance_id: docs-retention\n"+block+"\n"), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}
	cfg, err := config.Load([]string{"--config", path}, nil)
	if err != nil {
		t.Fatalf("documented retention example does not validate: %v", err)
	}
	if cfg.Retention == nil || cfg.Retention.WorkingRoots == nil || cfg.Retention.WorkingRoots.Period != "28d" {
		t.Fatalf("documented retention config parsed unexpectedly: %+v", cfg.Retention)
	}
	watch, ok := cfg.Retention.WorkingRoots.OverrideForStation("watch")
	if !ok || watch.Period != "7d" || watch.KeepLast == nil || *watch.KeepLast != 5 {
		t.Fatalf("documented working-root override parsed unexpectedly: %+v ok=%v", watch, ok)
	}
	if cfg.RollingArchives["adpp-ra"].Retention.Period != "28d" {
		t.Fatalf("documented rolling archive retention missing: %+v", cfg.RollingArchives["adpp-ra"])
	}
}

func TestDocumentedStationRetentionLoads(t *testing.T) {
	doc := readDoc(t, "06-stations.md")
	section := strings.Index(doc, "### Retention overrides")
	if section < 0 {
		t.Fatal("Retention overrides section not found in 06-stations.md")
	}
	rest := doc[section:]
	open := strings.Index(rest, "```yaml")
	if open < 0 {
		t.Fatal("station retention example code fence not found")
	}
	rest = rest[open+len("```yaml"):]
	close := strings.Index(rest, "```")
	if close < 0 {
		t.Fatal("station retention example code fence not closed")
	}
	block := strings.TrimSpace(rest[:close])
	stationYAML := "station_id: fast\nstation_name: fast\nschema_version: veriproc.station/v1\njoborder:\n  format: none\n" + block + "\n"
	path := filepath.Join(t.TempDir(), "station.yaml")
	if err := os.WriteFile(path, []byte(stationYAML), 0o600); err != nil {
		t.Fatalf("write temp station: %v", err)
	}
	def, err := stations.ReadDefinition(path, map[string]string{})
	if err != nil {
		t.Fatalf("documented station retention example does not parse: %v", err)
	}
	if def.Retention == nil || def.Retention.Period != "7d" {
		t.Fatalf("station retention = %+v", def.Retention)
	}
	if _, err := stations.SpecFromDefinition(def); err != nil {
		t.Fatalf("documented station retention example does not validate: %v", err)
	}
}

func TestDocumentedRetentionCLIAndAPIInventory(t *testing.T) {
	cliDoc := readDoc(t, "08-cli.md")
	restDoc := readDoc(t, "09-rest-api.md")
	modelDoc := readDoc(t, "14-data-model-reference.md")
	if !strings.Contains(cliDoc, "retention run") {
		t.Error("CLI doc missing retention run")
	}
	if !strings.Contains(restDoc, "/api/v1/maintenance/retention") {
		t.Error("REST doc missing retention endpoint")
	}
	if !strings.Contains(modelDoc, "cleanup_intents") || !strings.Contains(modelDoc, "cleanup_attempts") {
		t.Error("data model doc missing cleanup tables")
	}
	cliSrc := readSource(t, "cmd/veriproc/main.go")
	if !strings.Contains(cliSrc, `"retention"`) {
		t.Error("CLI dispatch does not wire retention command")
	}
	routerSrc := readSource(t, "internal/httpapi/router.go")
	if !strings.Contains(routerSrc, "/api/v1/maintenance/retention") {
		t.Error("HTTP router does not wire retention endpoint")
	}
	migSrc := readSource(t, "internal/store/migrations/0008_retention_cleanup.sql")
	for _, tbl := range []string{"cleanup_intents", "cleanup_attempts"} {
		if !strings.Contains(migSrc, tbl) {
			t.Errorf("migration missing %s", tbl)
		}
	}
}
