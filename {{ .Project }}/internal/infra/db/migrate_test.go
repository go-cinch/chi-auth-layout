package db

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"{{ .Computed.module_name_final }}/internal/modules/localization"

	"golang.org/x/crypto/bcrypt"
)

func TestEmbeddedMigrations(t *testing.T) {
	files, err := fs.Glob(SQLFiles, SQLRoot+"/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 6 {
		t.Fatalf("required auth migrations missing: %v", files)
	}
	for _, suffix := range []string{"01-auth-schema", "02-dictionary-default-data", "03-metadata-default-data", "04-action-default-data", "05-auth-default-data", "06-mail-template-default-data"} {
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

func parseSeedCatalog(t *testing.T, seed string) *localization.Catalog {
	t.Helper()
	localePattern := regexp.MustCompile(`INSERT INTO t_system_locale[^\n]*\n\s*'([A-Za-z0-9-]+)',\s*'([^']+)',\s*(TRUE|FALSE),\s*\d+,\s*\$json\$((?s:.*?))\$json\$::JSONB`)
	locales := make([]localization.Language, 0)
	messages := make(map[string]json.RawMessage)
	for _, match := range localePattern.FindAllStringSubmatch(seed, -1) {
		locales = append(locales, localization.Language{
			Tag:     match[1],
			Name:    match[2],
			Enabled: match[3] == "TRUE",
		})
		messages[match[1]] = json.RawMessage(match[4])
	}
	if len(locales) == 0 {
		t.Fatal("seed locales missing")
	}

	scopePattern := regexp.MustCompile(`\(\s*'([a-z][a-z0-9_-]*)',\s*(TRUE|FALSE),\s*\d+\s*\)`)
	scopes := make([]string, 0)
	disabledScopes := make([]string, 0)
	for _, match := range scopePattern.FindAllStringSubmatch(seed, -1) {
		scopes = append(scopes, match[1])
		if match[2] == "FALSE" {
			disabledScopes = append(disabledScopes, match[1])
		}
	}
	if len(scopes) == 0 {
		t.Fatal("seed scopes missing")
	}

	metaBlockIdx := strings.Index(seed, "INSERT INTO t_system_metadata")
	if metaBlockIdx < 0 {
		t.Fatal("seed t_system_metadata missing")
	}
	metaBlock := seed[metaBlockIdx:]
	defaultLocaleMatch := regexp.MustCompile(`VALUES \(\n\s*1,\n\s*(\d+),\n\s*'([^']+)'`).FindStringSubmatch(metaBlock)
	if len(defaultLocaleMatch) != 3 {
		t.Fatal("seed t_system_metadata header missing")
	}
	schemaVersion, err := strconv.Atoi(defaultLocaleMatch[1])
	if err != nil {
		t.Fatal(err)
	}
	jsonBlocks := regexp.MustCompile(`\$json\$((?s:.*?))\$json\$::JSONB`).FindAllStringSubmatch(metaBlock, -1)
	if len(jsonBlocks) != 2 {
		t.Fatalf("seed t_system_metadata JSON blocks = %d, want 2", len(jsonBlocks))
	}
	groupOrderMatch := regexp.MustCompile(`ARRAY\[\n((?s:.*?))\n\s*\]::TEXT\[\]`).FindStringSubmatch(metaBlock)
	groupOrder := make([]string, 0)
	if len(groupOrderMatch) == 2 {
		for _, item := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(groupOrderMatch[1], -1) {
			groupOrder = append(groupOrder, item[1])
		}
	}
	combined := map[string]any{
		"schema_version":   schemaVersion,
		"default_locale":   defaultLocaleMatch[2],
		"scopes":           scopes,
		"operations":       localization.FixedOperations,
		"group_order":      groupOrder,
		"group_defaults":   json.RawMessage(jsonBlocks[0][1]),
		"resource_catalog": json.RawMessage(jsonBlocks[1][1]),
		"locales":          locales,
		"messages":         messages,
	}
	if len(disabledScopes) > 0 {
		combined["disabled_scopes"] = disabledScopes
	}
	raw, err := json.Marshal(combined)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := localization.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestDefaultCatalogIncludesCurrentTOTPEndpoints(t *testing.T) {
	seed := readSeedMigration(t, "03-metadata-default-data")
	catalog := parseSeedCatalog(t, seed)
	feature, ok := catalog.ResourceCatalog.Buttons["admin:default:session:access"]
	if !ok {
		t.Fatal("default session access feature missing")
	}
	seen := map[string]int{}
	for _, endpoint := range feature.HTTP {
		seen[endpoint.Method+" "+endpoint.Path]++
	}
	for _, endpoint := range []string{
		"POST /auth/totp/setup",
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
}

func TestSingleUseConnectorRejectsReconnect(t *testing.T) {
	connector := &singleUseConnector{base: stubConnector{}}
	if _, err := connector.Connect(t.Context()); err != nil {
		t.Fatalf("first connect failed: %v", err)
	}
	if _, err := connector.Connect(t.Context()); err == nil {
		t.Fatal("expected second connect to fail after lock connection loss")
	}
}

type stubConnector struct{}

func (stubConnector) Connect(context.Context) (driver.Conn, error) { return stubDriverConn{}, nil }

func (stubConnector) Driver() driver.Driver { return nil }

type stubDriverConn struct{}

func (stubDriverConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }

func (stubDriverConn) Close() error { return nil }

func (stubDriverConn) Begin() (driver.Tx, error) { return nil, errors.New("not supported") }

func TestDefaultUserPasswordsMatchUsernames(t *testing.T) {
	contents := readSeedMigration(t, "05-auth-default-data")
	userPattern := regexp.MustCompile(`(?m)^\s*\(('[^']+'|NULL),\s*'([^']+)',\s*'[^']+',\s*1\)[,;]?$`)
	userMatches := userPattern.FindAllStringSubmatch(contents, -1)
	securityPattern := regexp.MustCompile(`(?m)^\s*\('([^']+)',\s*'(\$2[aby]\$[^']+)'\)[,;]?$`)
	securityMatches := securityPattern.FindAllSubmatch([]byte(contents), -1)
	expectedRoles := map[string]string{
		"super": "'super'",
{{ if not .Computed.only_super_final }}
		"guest": "'guest'", "readonly": "NULL", "write": "NULL",
		"nodelete": "NULL", "admin": "'admin'", "developer": "'developer'", "operator": "'operator'",
{{ end }}
	}
	if len(userMatches) != len(expectedRoles) {
		t.Fatalf("seed users = %d, want %d", len(userMatches), len(expectedRoles))
	}
	if len(securityMatches) != len(expectedRoles) {
		t.Fatalf("seed user security rows = %d, want %d", len(securityMatches), len(expectedRoles))
	}
	passwordsByUsername := make(map[string][]byte, len(securityMatches))
	for _, match := range securityMatches {
		username := string(match[1])
		if _, dup := passwordsByUsername[username]; dup {
			t.Fatalf("duplicate seed user security row for username=%s", username)
		}
		passwordsByUsername[username] = match[2]
	}
	for _, match := range userMatches {
		roleWord, username := match[1], match[2]
		if expected, exists := expectedRoles[username]; !exists || roleWord != expected {
			t.Fatalf("seed role for %q = %q, want %q", username, roleWord, expected)
		}
		delete(expectedRoles, username)
		passwordHash, exists := passwordsByUsername[username]
		if !exists {
			t.Fatalf("missing seed user security row for %q", username)
		}
		if err := bcrypt.CompareHashAndPassword(passwordHash, []byte(username)); err != nil {
			t.Fatalf("seed password for %q does not match its username: %v", username, err)
		}
	}
}

func TestDefaultAssignmentsReferenceSplitActionCatalog(t *testing.T) {
	actions := readSeedMigration(t, "04-action-default-data")
	accounts := readSeedMigration(t, "05-auth-default-data")
	dictionaries := readSeedMigration(t, "02-dictionary-default-data")
	metadataSeed := readSeedMigration(t, "03-metadata-default-data")
	if !strings.Contains(dictionaries, "'UI_PREFERENCES_PC_BASE'") {
		t.Fatal("dictionary seed is missing UI_PREFERENCES_PC_BASE")
	}
	for _, table := range []string{"INSERT INTO t_system_locale", "INSERT INTO t_system_scope", "INSERT INTO t_system_metadata"} {
		if !strings.Contains(metadataSeed, table) {
			t.Fatalf("metadata seed is missing %s", table)
		}
	}
	codes := make(map[string]bool)
	pattern := regexp.MustCompile(`(?m)^\s*\('[^']+',\s*'([^']+)',\s*'([^']+)',\s*\$json\$`)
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
	if len(codes) != 72 {
		t.Fatalf("seed action codes = %d, want 72", len(codes))
	}
	assignments := regexp.MustCompile(`(?m)^\s*\('[^']+',\s*'\{([^}]+)\}'::TEXT\[\]\)[,;]?$`).FindAllStringSubmatch(accounts, -1)
	const expectedAssignments = {{ if .Computed.only_super_final }}2{{ else }}16{{ end }}
	if len(assignments) != expectedAssignments {
		t.Fatalf("seed action assignments = %d, want %d", len(assignments), expectedAssignments)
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
	seed := readSeedMigration(t, "03-metadata-default-data")
	catalog := parseSeedCatalog(t, seed)
	type resourceBinding struct {
		ResourceKey string   `json:"resource_key"`
		Operation   string   `json:"operation"`
		FeatureKeys []string `json:"feature_keys"`
	}
	type definition struct {
		Bindings     *[]resourceBinding `json:"bindings"`
		Builtin      string             `json:"builtin"`
		ResourceKeys *[]string          `json:"resource_keys"`
		FeatureKeys  []string           `json:"feature_keys"`
	}
	actions := readSeedMigration(t, "04-action-default-data")
	pattern := regexp.MustCompile(`(?m)^\s*\('[^']+',\s*'[^']+',\s*'([^']+)',\s*\$json\$((?s:.*?))\$json\$::JSONB\)[,;]`)
	resolvedUI := make(map[string][]localization.ResourceUI)
	owners := make(map[string]string)
	buttons := make(map[string]bool)
	menus := make(map[string]bool)
	for _, match := range pattern.FindAllStringSubmatch(actions, -1) {
		word := match[1]
		raw := []byte(match[2])
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("decode %s fields: %v", word, err)
		}
		if _, exists := fields["ui"]; exists {
			t.Fatalf("%s must not persist derived ui", word)
		}
		if _, exists := fields["endpoints"]; exists {
			t.Fatalf("%s must not persist derived endpoints", word)
		}
		var config definition
		if err := json.Unmarshal(raw, &config); err != nil {
			t.Fatalf("decode %s: %v", word, err)
		}
		scope := strings.SplitN(word, ":", 2)[0]
		var uiItems []localization.ResourceUI
		switch {
		case config.Builtin == "default":
			if config.ResourceKeys == nil {
				t.Fatalf("%s missing default resource_keys", word)
			}
			grant, err := catalog.ResourceCatalog.ResolveResources(scope, *config.ResourceKeys, config.FeatureKeys, []string{"ui"})
			if err != nil {
				t.Fatalf("resolve default %s: %v", word, err)
			}
			uiItems = grant.UI
		case config.Builtin != "":
			t.Fatalf("%s uses unsupported builtin %q", word, config.Builtin)
		case config.Bindings != nil:
			for _, binding := range *config.Bindings {
				grant, err := catalog.ResolveResourceBinding(scope, binding.ResourceKey, binding.Operation, binding.FeatureKeys, []string{"ui"})
				if err != nil {
					t.Fatalf("resolve %s binding %+v: %v", word, binding, err)
				}
				uiItems = append(uiItems, grant.UI...)
			}
		default:
			t.Fatalf("%s missing bindings", word)
		}
		resolvedUI[word] = uiItems
		for _, ui := range uiItems {
			if ui.ButtonKeys == nil {
				t.Fatalf("%s must resolve an explicit button_keys array", word)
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
	if len(resolvedUI) != 72 {
		t.Fatalf("decoded action definitions = %d, want 72", len(resolvedUI))
	}
	hasButton := func(word, button string) bool {
		for _, ui := range resolvedUI[word] {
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
	for _, control := range []string{"edit", "approve", "lock", "unlock", "reset-totp", "reset-password"} {
		for _, scope := range []string{"admin", "h5"} {
			for _, word := range []string{scope + ":update:system:user", scope + ":grant:system:permission-admin", scope + ":update:system:developer"} {
				if !hasButton(word, scope+":btn:system:user:"+control) {
					t.Errorf("%s is missing control %s", word, control)
				}
			}
		}
	}
	for _, control := range []string{"edit", "edit-group", "reorder-groups"} {
		for _, scope := range []string{"admin", "h5"} {
			for _, word := range []string{scope + ":update:system:action", scope + ":grant:system:permission-admin", scope + ":update:system:developer"} {
				if !hasButton(word, scope+":btn:system:action:"+control) {
					t.Errorf("%s is missing action control %s", word, control)
				}
			}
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
	// Logical features also own buttons without cached action UI projections.
	for _, feature := range catalog.ResourceCatalog.Buttons {
		for _, button := range feature.Btn {
			buttons[button] = true
		}
	}
	menuOwners := make(map[string]string)
	for key := range catalog.ResourceCatalog.Resources {
		menuOwners[strings.Replace(key, ":", ":menu:", 1)] = key
	}
	for key, node := range catalog.ResourceCatalog.Resources {
		for menu := range node.Entries {
			menuOwners[menu] = key
		}
	}
	for _, locale := range []string{"zh-CN", "en-US"} {
		frontend := catalog.Messages[locale].Frontend
		resourceLabels, _ := frontend["resources"].(map[string]any)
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
	migration := readSeedMigration(t, "03-metadata-default-data")
	catalog := parseSeedCatalog(t, migration)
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
	migration := readSeedMigration(t, "06-mail-template-default-data")
	parts := strings.Split(migration, "$json$")
	if len(parts) != 27 {
		t.Fatal("expected thirteen mail templates")
	}
	styleAttr := regexp.MustCompile(`style="([^"]*)"`)
	for index := 1; index < len(parts); index += 2 {
		var content map[string]struct {
			Subject       string            `json:"subject"`
			HTML          string            `json:"html"`
			Text          string            `json:"text"`
			PreviewValues map[string]string `json:"preview_values"`
		}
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
			if expiresAt, ok := item.PreviewValues["expires_at"]; ok {
				if _, err := time.Parse(time.RFC3339, expiresAt); err != nil {
					t.Errorf("preview_values.expires_at in template %d (%s) is not RFC3339: %q", (index+1)/2, locale, expiresAt)
				}
			}
			for _, match := range styleAttr.FindAllStringSubmatch(item.HTML, -1) {
				seen := map[string]bool{}
				for _, decl := range strings.Split(match[1], ";") {
					prop, _, ok := strings.Cut(decl, ":")
					if !ok {
						continue
					}
					prop = strings.ToLower(strings.TrimSpace(prop))
					if prop == "" {
						continue
					}
					if seen[prop] {
						t.Errorf("duplicate inline CSS property %q in template %d (%s): %q", prop, (index+1)/2, locale, match[1])
					}
					seen[prop] = true
				}
			}
		}
	}
}

func TestBackendErrorCatalogSync(t *testing.T) {
	definedCodes := collectAppErrorCodes(t, filepath.Join("..", ".."))
	if len(definedCodes) == 0 {
		t.Fatal("no apperror codes discovered")
	}

	migration := readSeedMigration(t, "03-metadata-default-data")
	catalog := parseSeedCatalog(t, migration)

	for _, locale := range []string{"en-US", "zh-CN"} {
		raw, err := os.ReadFile(filepath.Join("..", "..", "common", "i18n", "locales", locale+".json"))
		if err != nil {
			t.Fatalf("read %s locale catalog: %v", locale, err)
		}
		var embedded map[string]string
		if err := json.Unmarshal(raw, &embedded); err != nil {
			t.Fatalf("decode %s locale catalog: %v", locale, err)
		}
		seeded := catalog.Messages[locale].Backend

		for code := range definedCodes {
			if strings.TrimSpace(embedded[code]) == "" {
				t.Errorf("%s locales JSON is missing translation for %s", locale, code)
			}
			if strings.TrimSpace(seeded[code]) == "" {
				t.Errorf("%s t_system_locale messages.backend is missing translation for %s", locale, code)
			}
			if embedded[code] != seeded[code] {
				t.Errorf("%s translation mismatch for %s: locales=%q, seed=%q", locale, code, embedded[code], seeded[code])
			}
		}
		for code := range embedded {
			if !definedCodes[code] {
				t.Errorf("%s locales JSON contains undefined error code %s", locale, code)
			}
		}
		for code := range seeded {
			if !definedCodes[code] {
				t.Errorf("%s t_system_locale messages.backend contains undefined error code %s", locale, code)
			}
		}
	}
}

func collectAppErrorCodes(t *testing.T, internalRoot string) map[string]bool {
	t.Helper()
	codes := map[string]bool{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(internalRoot, func(filePath string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, filePath, nil, 0)
		if err != nil {
			return err
		}
		inAppError := file.Name.Name == "apperror"
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) != 2 {
				return true
			}
			isNew := false
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if ident, ok := fn.X.(*ast.Ident); ok && ident.Name == "apperror" && fn.Sel.Name == "New" {
					isNew = true
				}
			case *ast.Ident:
				if inAppError && fn.Name == "New" {
					isNew = true
				}
			}
			if !isNew {
				return true
			}
			literal, ok := call.Args[0].(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			code, err := strconv.Unquote(literal.Value)
			if err == nil && code != "" {
				codes[code] = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("scan apperror codes: %v", err)
	}
	return codes
}
