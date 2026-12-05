package db

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"
	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"github.com/jackc/pgx/v5"
	"github.com/pashagolub/pgxmock/v5"
	"golang.org/x/crypto/bcrypt"
)

func TestEmbeddedMigrations(t *testing.T) {
	files, err := fs.Glob(SQLFiles, SQLRoot+"/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 5 {
		t.Fatalf("required auth migrations missing: %v", files)
	}
	for _, suffix := range []string{"01-auth-schema", "02-auth-default-data", "03-action-default-data", "04-dictionary-default-data", "05-mail-template-default-data"} {
		matches, err := fs.Glob(SQLFiles, SQLRoot+"/*-"+suffix+".sql")
		if err != nil || len(matches) != 1 {
			t.Fatalf("expected one migration %s, found %v: %v", suffix, matches, err)
		}
	}
	for _, name := range files {
		contents, err := SQLFiles.ReadFile(name)
		if err != nil {
			t.Fatalf("read embedded migration %q: %v", name, err)
		}
		if len(contents) == 0 {
			t.Fatalf("embedded migration %q is empty", name)
		}
	}
}

func TestDefaultCatalogIncludesCurrentTOTPEndpoints(t *testing.T) {
	seed := readSeedMigration(t, "04-dictionary-default-data")
	pattern := regexp.MustCompile(`'I18N_CATALOG',\s*'[^']+',\s*'((?:[^']|'')*)'::(?i:jsonb)`)
	match := pattern.FindStringSubmatch(seed)
	if len(match) != 2 {
		t.Fatal("localization catalog missing")
	}
	catalog, err := localization.Parse([]byte(strings.ReplaceAll(match[1], "''", "'")))
	if err != nil {
		t.Fatal(err)
	}
	feature, ok := catalog.ResourceCatalog.Buttons["admin:default:session:access"]
	if !ok {
		t.Fatal("default session access feature missing")
	}
	seen := map[string]int{}
	for _, endpoint := range feature.HTTP {
		seen[endpoint.Method+" "+endpoint.Path]++
	}
	for _, endpoint := range []string{
		"GET /auth/totp", "POST /auth/totp/challenge", "POST /auth/totp/setup",
		"POST /auth/totp/confirm", "POST /auth/totp/test",
	} {
		if seen[endpoint] != 1 {
			t.Errorf("default session access must grant %s exactly once, got %d", endpoint, seen[endpoint])
		}
	}
	for endpoint := range seen {
		if strings.Contains(endpoint, "/totp/reset") {
			t.Errorf("default session access grants administrator Verification reset: %s", endpoint)
		}
	}
	for key, feature := range catalog.ResourceCatalog.Buttons {
		for _, endpoint := range feature.HTTP {
			if endpoint.Path == "/auth/totp/verify" {
				t.Errorf("retired standalone verification remains in %s", key)
			}
		}
	}
}

func TestMigrateUpPreservesDatabaseError(t *testing.T) {
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	pool := migrationMockPool{PgxPoolIface: mock}
	sqlDB := openMigrationMockSQL(t, pool)
	failure := errors.New("migration table unavailable")
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectQuery("TableExists").WithArgs(pgxmock.AnyArg()).WillReturnError(failure)
	mock.ExpectRollback()
	if err := migrateUp(t.Context(), pool, sqlDB); !errors.Is(err, failure) {
		t.Fatalf("migration database failure = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateUpDoesNotReplayAppliedMigrations(t *testing.T) {
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	mock, err := pgxmock.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	defer mock.Close()
	pool := migrationMockPool{PgxPoolIface: mock}
	sqlDB := openMigrationMockSQL(t, pool)
	files, err := fs.Glob(SQLFiles, SQLRoot+"/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	rows := mock.NewRows([]string{"id", "applied_at"})
	for _, name := range files {
		rows.AddRow(path.Base(name), time.Unix(1, 0))
	}
	mock.ExpectBegin()
	mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(pgxmock.NewResult("SELECT", 1))
	mock.ExpectQuery("TableExists").WithArgs(pgxmock.AnyArg()).WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery("ColumnExists").WithArgs(pgxmock.AnyArg(), pgxmock.AnyArg()).WillReturnRows(mock.NewRows([]string{"exists"}).AddRow(true))
	versions := mock.NewRows([]string{"line", "version", "created_at"})
	for version := int64(1); version <= 8; version++ {
		versions.AddRow("main", version, time.Unix(1, 0))
	}
	mock.ExpectQuery("RiverMigrationGetByLine").WithArgs(pgxmock.AnyArg()).WillReturnRows(versions)
	mock.ExpectCommit()
	mock.ExpectExec(`(?i)create table if not exists "schema_migrations"`).WillReturnResult(pgxmock.NewResult("CREATE TABLE", 0))
	mock.ExpectQuery(`SELECT \* FROM "schema_migrations"`).WillReturnRows(rows)
	if err := migrateUp(t.Context(), pool, sqlDB); err != nil {
		t.Fatalf("already migrated database: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record["msg"] != "database migrations applied: 0" || record["operation"] != "database_migrate" || record["outcome"] != "success" || record["driver"] != "pgx" || record["applied"] != float64(0) {
		t.Fatalf("migration log = %#v", record)
	}
}

type migrationMockPool struct{ pgxmock.PgxPoolIface }

func (p migrationMockPool) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := p.PgxPoolIface.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return migrationMockTx{Tx: tx}, nil
}

type migrationMockTx struct{ pgx.Tx }

func (migrationMockTx) Conn() *pgx.Conn { return nil }

type migrationMockConnector struct{ pool Pool }

func openMigrationMockSQL(t *testing.T, pool Pool) *sql.DB {
	t.Helper()
	database := sql.OpenDB(migrationMockConnector{pool: pool})
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func (c migrationMockConnector) Connect(context.Context) (driver.Conn, error) {
	return migrationMockConn{pool: c.pool}, nil
}

func (c migrationMockConnector) Driver() driver.Driver { return migrationMockDriver{pool: c.pool} }

type migrationMockDriver struct{ pool Pool }

func (d migrationMockDriver) Open(string) (driver.Conn, error) {
	return migrationMockConn{pool: d.pool}, nil
}

type migrationMockConn struct{ pool Pool }

func (migrationMockConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("not supported")
}

func (migrationMockConn) Close() error { return nil }

func (migrationMockConn) Begin() (driver.Tx, error) {
	return nil, errors.New("not supported")
}

func (c migrationMockConn) ExecContext(ctx context.Context, query string, named []driver.NamedValue) (driver.Result, error) {
	args := make([]any, len(named))
	for index, item := range named {
		args[index] = item.Value
	}
	tag, err := c.pool.Exec(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return driver.RowsAffected(tag.RowsAffected()), nil
}

func (c migrationMockConn) QueryContext(ctx context.Context, query string, named []driver.NamedValue) (driver.Rows, error) {
	args := make([]any, len(named))
	for index, item := range named {
		args[index] = item.Value
	}
	rows, err := c.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	cols := make([]string, len(rows.FieldDescriptions()))
	for index, fd := range rows.FieldDescriptions() {
		cols[index] = fd.Name
	}
	return &migrationMockRows{rows: rows, cols: cols}, nil
}

type migrationMockRows struct {
	rows pgx.Rows
	cols []string
}

func (r *migrationMockRows) Columns() []string { return r.cols }

func (r *migrationMockRows) Close() error {
	r.rows.Close()
	return r.rows.Err()
}

func (r *migrationMockRows) Next(dest []driver.Value) error {
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return io.EOF
	}
	values, err := r.rows.Values()
	if err != nil {
		return err
	}
	for index, value := range values {
		dest[index] = value
	}
	return nil
}

func TestDefaultUserPasswordsMatchUsernames(t *testing.T) {
	contents := readSeedMigration(t, "02-auth-default-data")
	pattern := regexp.MustCompile(`(?m)^\s*\(\d+,\s*(\d+|NULL),\s*'([^']+)',\s*'[^']+',\s*'([^']+)',\s*1,\s*'[^']*'\)[,;]$`)
	matches := pattern.FindAllSubmatch([]byte(contents), -1)
	expectedRoles := map[string]string{
		"super": "1",
{{ if not .Computed.only_super_final }}
		"guest": "2", "readonly": "NULL", "write": "NULL",
		"nodelete": "NULL", "admin": "3", "developer": "4", "operator": "5",
{{ end }}
	}
	if len(matches) != len(expectedRoles) {
		t.Fatalf("seed users = %d, want %d", len(matches), len(expectedRoles))
	}
	for _, match := range matches {
		roleID, username, passwordHash := string(match[1]), string(match[2]), match[3]
		if expected, exists := expectedRoles[username]; !exists || roleID != expected {
			t.Fatalf("seed role for %q = %q, want %q", username, roleID, expected)
		}
		delete(expectedRoles, username)
		if err := bcrypt.CompareHashAndPassword(passwordHash, []byte(username)); err != nil {
			t.Fatalf("seed password for %q does not match its username: %v", username, err)
		}
	}
}

func TestDefaultAssignmentsReferenceSplitActionCatalog(t *testing.T) {
	actions := readSeedMigration(t, "03-action-default-data")
	accounts := readSeedMigration(t, "02-auth-default-data")
	dictionaries := readSeedMigration(t, "04-dictionary-default-data")
	if strings.Contains(accounts, "INSERT INTO t_action ") || strings.Contains(accounts, "INSERT INTO t_dictionary ") {
		t.Fatal("account seed still owns permission or dictionary data")
	}
	if !strings.Contains(dictionaries, "'I18N_CATALOG'") {
		t.Fatal("dictionary seed is missing the localization catalog")
	}
	codes := make(map[string]bool)
	pattern := regexp.MustCompile(`(?m)^\s*\(\d+,\s*'[^']+',\s*'([^']+)',\s*'([^']+)',\s*'`)
	operations := map[string]bool{
		"all": true, "default": true, "read": true, "create": true,
		"update": true, "delete": true, "grant": true,
	}
	deleteActions := 0
	for _, match := range pattern.FindAllStringSubmatch(actions, -1) {
		codes[match[1]] = true
		parts := strings.Split(match[2], ":")
		if len(parts) != 4 || !operations[parts[1]] {
			t.Fatalf("seed permission must use scope:operation:module:resource: %q", match[2])
		}
		if parts[1] == "delete" {
			deleteActions++
		}
	}
	if deleteActions != 14 {
		t.Fatalf("seed delete permissions = %d, want 14", deleteActions)
	}
	if len(codes) != 70 {
		t.Fatalf("seed action codes = %d, want 70", len(codes))
	}
	assignments := regexp.MustCompile(`(?m)^\s*\(\d+,\s*'[^']+',\s*'[^']+',\s*'([^']+)'\)[,;]$`).FindAllStringSubmatch(accounts, -1)
	const expectedAssignments = {{ if .Computed.only_super_final }}1{{ else }}8{{ end }}
	if len(assignments) != expectedAssignments {
		t.Fatalf("seed role/group assignments = %d, want %d", len(assignments), expectedAssignments)
	}
	for _, assignment := range assignments {
		for _, code := range strings.Split(assignment[1], ",") {
			if !codes[code] {
				t.Errorf("assignment references missing action code %q", code)
			}
		}
	}
}

func TestDefaultActionButtonCatalog(t *testing.T) {
	type binding struct {
		MenuKey       string          `json:"menu_key"`
		ParentMenuKey string          `json:"parent_menu_key"`
		ButtonKeys    []string        `json:"button_keys"`
		LegacyButton  json.RawMessage `json:"button_key"`
	}
	type definition struct {
		UI []binding `json:"ui"`
	}
	actions := readSeedMigration(t, "03-action-default-data")
	pattern := regexp.MustCompile(`(?m)^\s*\(\d+,\s*'[^']+',\s*'[^']+',\s*'([^']+)',\s*'((?:[^']|'')*)'::(?i:jsonb)\)[,;]`)
	configs := make(map[string]definition)
	owners := make(map[string]string)
	buttons := make(map[string]bool)
	menus := make(map[string]bool)
	for _, match := range pattern.FindAllStringSubmatch(actions, -1) {
		word := match[1]
		var config definition
		if err := json.Unmarshal([]byte(strings.ReplaceAll(match[2], "''", "'")), &config); err != nil {
			t.Fatalf("decode %s: %v", word, err)
		}
		configs[word] = config
		for _, ui := range config.UI {
			if ui.LegacyButton != nil || ui.ButtonKeys == nil {
				t.Fatalf("%s must use an explicit button_keys array", word)
			}
			parts := strings.SplitN(ui.MenuKey, ":", 3)
			if len(parts) != 3 || parts[1] != "menu" || parts[2] == "" {
				t.Fatalf("invalid menu key: %q", ui.MenuKey)
			}
			menus[ui.MenuKey] = true
			if ui.ParentMenuKey != "" {
				if !strings.HasPrefix(ui.ParentMenuKey, parts[0]+":menu:") {
					t.Fatalf("parent menu %q must use the same scope:menu namespace", ui.ParentMenuKey)
				}
				menus[ui.ParentMenuKey] = true
			}
			prefix := parts[0] + ":btn:" + parts[2] + ":"
			for _, button := range ui.ButtonKeys {
				if button == word || !strings.HasPrefix(button, prefix) || button == prefix {
					t.Fatalf("button %q must identify an independent control on %s", button, ui.MenuKey)
				}
				key := word + "\x00" + ui.MenuKey + "\x00" + button
				if owner, exists := owners[key]; exists {
					t.Fatalf("button %q is repeated across %s and %s", button, owner, word)
				}
				owners[key] = word
				buttons[button] = true
			}
		}
	}
	if len(configs) != 70 {
		t.Fatalf("decoded action definitions = %d, want 70", len(configs))
	}
	hasButton := func(word, button string) bool {
		for _, ui := range configs[word].UI {
			for _, key := range ui.ButtonKeys {
				if key == button {
					return true
				}
			}
		}
		return false
	}
	for _, control := range []string{"query", "refresh", "view-detail"} {
		if !hasButton("admin:read:system:user", "admin:btn:system:user:"+control) {
			t.Errorf("user read permission is missing control %s", control)
		}
	}
	for _, control := range []string{"delete", "delete-selected"} {
		if !hasButton("admin:delete:system:user", "admin:btn:system:user:"+control) {
			t.Errorf("user delete permission is missing control %s", control)
		}
	}
	for _, kind := range []string{"login", "operation"} {
		button := "admin:btn:audit:" + kind + ":export-report"
		if !hasButton("admin:read:audit:"+kind, button) {
			t.Errorf("audit %s export must be a selectable feature within read", kind)
		}
	}
	dictionaries := readSeedMigration(t, "04-dictionary-default-data")
	catalogPattern := regexp.MustCompile(`'I18N_CATALOG',\s*'[^']+',\s*'((?:[^']|'')*)'::(?i:jsonb)`)
	match := catalogPattern.FindStringSubmatch(dictionaries)
	if len(match) != 2 {
		t.Fatal("localization catalog missing")
	}
	var catalog localization.Catalog
	if err := json.Unmarshal([]byte(strings.ReplaceAll(match[1], "''", "'")), &catalog); err != nil {
		t.Fatal(err)
	}
	// Logical features also own buttons without cached action UI projections.
	for _, feature := range catalog.ResourceCatalog.Buttons {
		for _, button := range feature.Btn {
			buttons[button] = true
		}
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		frontend := catalog.Messages[locale].Frontend
		resourceLabels, _ := frontend["resources"].(map[string]any)
		menuOwners := catalog.ResourceCatalog.MenuResourceKeys()
		for menu := range menus {
			label, _ := resourceLabels[menuOwners[menu]].(string)
			if strings.TrimSpace(label) == "" {
				t.Errorf("%s is missing the label for %s", locale, menu)
			}
		}
		labels, _ := frontend["buttons"].(map[string]any)
		if len(labels) != len(buttons) {
			t.Errorf("%s has %d button labels for %d controls", locale, len(labels), len(buttons))
		}
		for button := range buttons {
			label, _ := labels[button].(string)
			if strings.TrimSpace(label) == "" {
				t.Errorf("%s is missing the label for %s", locale, button)
			}
		}
	}
}

func readSeedMigration(t *testing.T, suffix string) string {
	t.Helper()
	files, err := fs.Glob(SQLFiles, SQLRoot+"/*-"+suffix+".sql")
	if err != nil || len(files) != 1 {
		t.Fatalf("seed migration %s = %v, %v", suffix, files, err)
	}
	content, err := SQLFiles.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestBaselineResourceSorts(t *testing.T) {
	migration := readSeedMigration(t, "04-dictionary-default-data")
	match := regexp.MustCompile(`'I18N_CATALOG',\s*'[^']+',\s*'((?:[^']|'')*)'::(?i:jsonb)`).FindStringSubmatch(migration)
	if len(match) != 2 {
		t.Fatal("missing catalog")
	}
	var catalog localization.Catalog
	if err := json.Unmarshal([]byte(strings.ReplaceAll(match[1], "''", "'")), &catalog); err != nil {
		t.Fatal(err)
	}
	resources := catalog.ResourceCatalog.Resources
	groups := map[string][]string{}
	for key, node := range resources {
		group := strings.SplitN(key, ":", 2)[0] + "|" + node.Parent
		groups[group] = append(groups[group], key)
	}
	for group, keys := range groups {
		seen := map[int]bool{}
		for _, key := range keys {
			value := resources[key].Sort
			if value < 0 || value >= len(keys) || seen[value] {
				t.Fatalf("%s has a non-contiguous or duplicate sort: %s=%d", group, key, value)
			}
			seen[value] = true
		}
	}
	for key, node := range resources {
		index := 0
		for _, child := range node.ChildOrder {
			if child.Kind != "node" {
				continue
			}
			if resources[child.Key].Sort != index {
				t.Fatalf("%s child order disagrees with sort for %s", key, child.Key)
			}
			index++
		}
	}
	for index, key := range []string{"admin:system:user", "admin:system:user-group", "admin:system:role", "admin:system:action", "admin:system:dictionary", "admin:system:msg", "admin:system:developer", "admin:system:mail-template"} {
		if resources[key].Sort != index {
			t.Fatalf("system menu moved: %s", key)
		}
	}
}

func TestMailTemplateBaselineJSON(t *testing.T) {
	migration := readSeedMigration(t, "05-mail-template-default-data")
	parts := strings.Split(migration, "$template$")
	if len(parts) != 19 {
		t.Fatal("expected nine mail templates")
	}
	for index := 1; index < len(parts); index += 2 {
		var content map[string]struct{ Subject, HTML, Text string }
		if err := json.Unmarshal([]byte(parts[index]), &content); err != nil {
			t.Fatal(err)
		}
		for _, locale := range []string{"zh-CN", "en-US"} {
			item := content[locale]
			if item.Subject == "" || item.HTML == "" || item.Text == "" {
				t.Fatal("incomplete seed translation", index, locale)
			}
			if !strings.Contains(item.HTML, `src="{{ .Computed.email_logo_url_final }}"`) {
				t.Fatal("brand logo URL missing", index, locale)
			}
		}
	}
}
