package auth

import (
	"slices"
	"testing"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

func TestPermissionNavigation(t *testing.T) {
	t.Parallel()
	no := false
	page := func(parent, menu, path string, order int) localization.Resource {
		return localization.Resource{Kind: "resource", Parent: parent, Sort: order, Entries: map[string]localization.ResourceEntry{menu: {Path: path}}}
	}
	catalog := localization.ResourceCatalog{Resources: map[string]localization.Resource{
		"admin:default":         {Kind: "directory", FrontendVisible: &no, Sort: 0, References: []string{"admin:audit:user"}},
		"admin:default:profile": page("admin:default", "admin:menu:profile", "/profile", 0),
		"admin:system":          {Kind: "directory", Sort: 20},
		"admin:system:role":     page("admin:system", "admin:menu:role", "/system/role", 0),
		"admin:audit": {Kind: "directory", Sort: 10, ChildOrder: []localization.ResourceChildOrder{
			{Kind: "node", Key: "admin:audit:logs"}, {Kind: "node", Key: "admin:audit:user"}}},
		"admin:audit:user":  page("admin:audit", "admin:menu:system:user", "/system/user", 0),
		"admin:audit:logs":  page("admin:audit", "admin:menu:logs", "/audit/login", 10),
		"admin:hidden":      {Kind: "directory", Sort: 1, FrontendVisible: &no},
		"admin:hidden:page": page("admin:hidden", "admin:menu:hidden", "/hidden", 0),
		"mini:other":        {Kind: "directory"},
	}}
	menus := []PermissionMenu{
		{MenuKey: "admin:menu:system:user", MenuPath: "/system/user"},
		{MenuKey: "admin:menu:logs", MenuPath: "/audit/login"},
		{MenuKey: "admin:menu:profile", MenuPath: "/profile"},
		{MenuKey: "admin:menu:hidden", MenuPath: "/hidden"},
	}
	navigation := permissionNavigation(catalog, "admin", menus)
	if len(navigation) != 1 || navigation[0].ResourceKey != "admin:audit" || len(navigation[0].Children) != 2 {
		t.Fatalf("unexpected navigation: %+v", navigation)
	}
	if navigation[0].Children[0].MenuPath != "/audit/login" || navigation[0].Children[1].MenuPath != "/system/user" {
		t.Fatalf("catalog ordering or moved route lost: %+v", navigation[0].Children)
	}
	if len(menus) != 4 {
		t.Fatal("navigation must not change permissions")
	}
	yes := true
	root := catalog.Resources["admin:default"]
	root.FrontendVisible = &yes
	catalog.Resources["admin:default"] = root
	navigation = permissionNavigation(catalog, "admin", menus)
	if len(navigation) != 2 || len(navigation[0].Children) != 1 || navigation[0].Children[0].MenuPath != "/profile" {
		t.Fatalf("explicit visibility or reference deduplication failed: %+v", navigation)
	}
	if got := permissionNavigation(catalog, "admin", nil); len(got) != 0 {
		t.Fatalf("unauthorized navigation: %+v", got)
	}
}

func TestNavigationVisibilityUsesExplicitFlag(t *testing.T) {
	t.Parallel()
	no := false
	catalog := localization.ResourceCatalog{Resources: map[string]localization.Resource{
		"admin:renamed":         {Kind: "directory", FrontendVisible: &no},
		"admin:renamed:profile": {Kind: "resource", Parent: "admin:renamed", Entries: map[string]localization.ResourceEntry{"admin:menu:profile": {Path: "/profile"}}},
		"admin:default":         {Kind: "directory"},
		"admin:default:user":    {Kind: "resource", Parent: "admin:default", Entries: map[string]localization.ResourceEntry{"admin:menu:user": {Path: "/system/user"}}},
	}}
	menus := []PermissionMenu{
		{MenuKey: "admin:menu:profile", MenuPath: "/profile"},
		{MenuKey: "admin:menu:user", MenuPath: "/system/user"},
	}
	navigation := permissionNavigation(catalog, "admin", menus)
	if len(navigation) != 1 || navigation[0].ResourceKey != "admin:default" {
		t.Fatalf("visibility depends on key instead of explicit flag: %+v", navigation)
	}
}

func permissionNavigation(catalog localization.ResourceCatalog, scope string, menus []PermissionMenu) []PermissionNavigation {
	p := Permission{Menus: menus}
	p.projectNavigation(catalog, scope)
	return p.Navigation
}

func TestSharedPageKeepsVisibleEntryAndGrantedButtons(t *testing.T) {
	t.Parallel()
	hidden := false
	catalog := localization.ResourceCatalog{Resources: map[string]localization.Resource{
		"admin:hidden":      {Kind: "directory", FrontendVisible: &hidden},
		"admin:hidden:a":    {Parent: "admin:hidden", Entries: map[string]localization.ResourceEntry{"alias": {Path: "/roles"}}},
		"admin:system":      {Kind: "directory"},
		"admin:system:role": {Parent: "admin:system", Entries: map[string]localization.ResourceEntry{"role": {Path: "/roles"}, "role-alias": {Path: "/roles"}}},
	}}
	p := Permission{Menus: []PermissionMenu{
		{MenuKey: "alias", MenuPath: "/roles", Buttons: []string{"query"}},
		{MenuKey: "role", ParentMenuKey: "system", MenuPath: "/roles", Buttons: []string{"query", "edit"}},
		{MenuKey: "role-alias", MenuPath: "/roles", Buttons: []string{"view"}},
		{MenuKey: "other", MenuPath: "/other", Buttons: []string{"other-button"}},
	}}
	p.projectNavigation(catalog, "admin")
	if len(p.Menus) != 2 || p.Menus[0].MenuKey != "role" || p.Menus[0].ParentMenuKey != "system" ||
		!slices.Equal(p.Menus[0].Buttons, []string{"query", "edit", "view"}) || !slices.Equal(p.Menus[1].Buttons, []string{"other-button"}) {
		t.Fatalf("unexpected route permissions: %+v", p.Menus)
	}
	if len(p.Navigation) != 1 || len(p.Navigation[0].Children) != 1 || p.Navigation[0].Children[0].MenuKey != "role" {
		t.Fatalf("unexpected navigation: %+v", p.Navigation)
	}
}

func TestNestedAndLeafFrontendVisibility(t *testing.T) {
	t.Parallel()
	hidden := false
	catalog := localization.ResourceCatalog{Resources: map[string]localization.Resource{
		"admin:system":             {Kind: "directory", Sort: 1},
		"admin:system:user":        {Kind: "resource", Parent: "admin:system", Sort: 1, Entries: map[string]localization.ResourceEntry{"admin:menu:system:user": {Path: "/system/user"}}},
		"admin:system:role":        {Kind: "resource", Parent: "admin:system", Sort: 2, FrontendVisible: &hidden, Entries: map[string]localization.ResourceEntry{"admin:menu:system:role": {Path: "/system/role"}}},
		"admin:system:sub":         {Kind: "directory", Parent: "admin:system", Sort: 3, FrontendVisible: &hidden},
		"admin:system:sub:setting": {Kind: "resource", Parent: "admin:system:sub", Sort: 1, Entries: map[string]localization.ResourceEntry{"admin:menu:system:setting": {Path: "/system/setting"}}},
	}}
	p := Permission{Menus: []PermissionMenu{
		{MenuKey: "admin:menu:system:user", MenuPath: "/system/user"},
		{MenuKey: "admin:menu:system:role", MenuPath: "/system/role"},
		{MenuKey: "admin:menu:system:setting", MenuPath: "/system/setting"},
	}}
	p.projectNavigation(catalog, "admin")
	if len(p.Menus) != 3 {
		t.Fatalf("hiding menus must not remove route permissions: %+v", p.Menus)
	}
	if len(p.Navigation) != 1 || len(p.Navigation[0].Children) != 1 || p.Navigation[0].Children[0].ResourceKey != "admin:system:user" {
		t.Fatalf("expected only visible leaf resource in navigation, got %+v", p.Navigation)
	}
}
