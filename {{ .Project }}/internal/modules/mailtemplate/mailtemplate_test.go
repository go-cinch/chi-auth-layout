package mailtemplate

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func testModule(t *testing.T) (*Module, *db.Store) {
	t.Helper()
	store := dbtest.Open(t)
	dbtest.SeedParticipants(t, store)
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	return New(store, limits), store
}

func rawTestModule(t *testing.T) *Module {
	t.Helper()
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	return New(dbtest.OpenRaw(t), limits)
}

func sampleNames() Names {
	return Names{"zh-CN": "测试模板", "en-US": "Test"}
}

func sampleContent() Content {
	return Content{
		"zh-CN": {Subject: "验证码", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "code", PreviewValues: map[string]string{"code": "123456"}},
		"en-US": {Subject: "Code", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "Code", PreviewValues: map[string]string{}},
	}
}

func TestParametersAndValidation(t *testing.T) {
	t.Parallel()
	if got := Parameters("\x7b\x7b code \x7d\x7d \x7b\x7bcode\x7d\x7d \x7b\x7baccount\x7d\x7d"); !reflect.DeepEqual(got, []string{"code", "account"}) {
		t.Fatal(got)
	}
	defaultLocales := []string{"zh-CN", "en-US"}
	if err := validate(sampleNames(), "verification", sampleContent(), defaultLocales, true); err != nil {
		t.Fatal(err)
	}
	for _, category := range []string{"verification", "confirmation", "security", "notification", "recovery"} {
		if !validCategory(category) {
			t.Fatal(category)
		}
		code, ok := categoryCode(category)
		if !ok {
			t.Fatalf("missing code for %s", category)
		}
		got, err := categoryName(code)
		if err != nil || got != category {
			t.Fatalf("roundtrip %s -> %d -> %q (%v)", category, code, got, err)
		}
	}
	if _, err := categoryName(99); err == nil {
		t.Fatal("unknown category code accepted")
	}
	var scanned string
	for _, raw := range []any{int16(1), int32(2), int64(3), int(4)} {
		if err := scanCategory(&scanned).Scan(raw); err != nil {
			t.Fatalf("scan %T: %v", raw, err)
		}
	}
	for _, bad := range []any{"invalid", int16(99)} {
		if err := scanCategory(&scanned).Scan(bad); err == nil {
			t.Fatalf("accepted invalid scan value %#v", bad)
		}
	}
	if got := resolveName(Names{"fr-FR": "Bonjour", "de-DE": "Hallo"}, "ja-JP", "zh-CN", []string{"zh-CN", "en-US"}); got != "Hallo" {
		t.Fatalf("sorted fallback = %q", got)
	}
	if got := resolveName(Names{"en-US": "English"}, "ja-JP", "zh-CN", []string{"zh-CN", "en-US"}); got != "English" {
		t.Fatalf("enabled fallback = %q", got)
	}
	if got := resolveName(Names{}, "zh-CN", "zh-CN", []string{"zh-CN"}); got != "" {
		t.Fatalf("empty fallback = %q", got)
	}
	for _, edit := range []func(Content){
		func(c Content) { delete(c, "zh-CN") },
		func(c Content) { c["other"] = c["en-US"]; delete(c, "zh-CN") },
		func(c Content) { v := c["zh-CN"]; v.Subject = ""; c["zh-CN"] = v },
		func(c Content) { v := c["zh-CN"]; v.Subject = "a\nb"; c["zh-CN"] = v },
		func(c Content) { v := c["zh-CN"]; v.HTML = ""; c["zh-CN"] = v },
		func(c Content) { v := c["zh-CN"]; v.HTML = "\x7b\x7bbad()\x7d\x7d"; c["zh-CN"] = v },
		func(c Content) { v := c["zh-CN"]; v.PreviewValues["bad name"] = "x"; c["zh-CN"] = v },
		func(c Content) { v := c["zh-CN"]; v.PreviewValues["code"] = strings.Repeat("a", 10001); c["zh-CN"] = v },
	} {
		c := sampleContent()
		edit(c)
		if !errors.Is(validate(sampleNames(), "notification", c, defaultLocales, true), ErrInvalid) {
			t.Fatal("accepted invalid content")
		}
	}
	for _, names := range []Names{
		{},
		{"zh-CN": "", "en-US": "   "},
		{"zh-CN": strings.Repeat("中", 101), "en-US": "Ok"},
		{"zh-CN": "a\nb", "en-US": "Ok"},
		{"fr-FR": "Bonjour"},
	} {
		if validate(names, "notification", sampleContent(), defaultLocales, false) == nil {
			t.Fatalf("accepted invalid names: %+v", names)
		}
	}
	// Draft allows filling only one enabled locale name; publish requires all enabled locales.
	partialNames := Names{"zh-CN": "仅中文草稿", "en-US": ""}
	if err := validate(partialNames, "notification", sampleContent(), defaultLocales, false); err != nil {
		t.Fatalf("draft should accept single-locale name: %v", err)
	}
	if !errors.Is(validate(partialNames, "notification", sampleContent(), defaultLocales, true), ErrInvalid) {
		t.Fatal("publish should reject missing locale name")
	}
	if validate(sampleNames(), "unknown", sampleContent(), defaultLocales, false) == nil {
		t.Fatal("invalid category")
	}
	c := sampleContent()
	v := c["zh-CN"]
	v.HTML = ""
	v.Subject = ""
	c["zh-CN"] = v
	if err := validate(Names{"zh-CN": "草稿"}, "notification", c, defaultLocales, false); err != nil {
		t.Fatal(err)
	}
}

type stubLocales struct {
	defaultLocale string
	enabled       []string
}

func (s stubLocales) DefaultLocale() string    { return s.defaultLocale }
func (s stubLocales) EnabledLocales() []string { return s.enabled }

func TestDynamicLocaleValidation(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	m.SetLocales(stubLocales{defaultLocale: "en-US", enabled: []string{"en-US", "ja-JP"}})
	if m.defaultLocale() != "en-US" || !reflect.DeepEqual(m.enabledLocales(), []string{"en-US", "ja-JP"}) {
		t.Fatalf("unexpected locales: %q %v", m.defaultLocale(), m.enabledLocales())
	}
	if _, err := m.Create(t.Context(), CreateInput{TemplateID: "notice.ja", Names: Names{"en-US": "JA"}, Category: "notification", Content: sampleContent()}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for mismatched locales, got %v", err)
	}
	jaNames := Names{"en-US": "JA", "ja-JP": "日本語通知"}
	jaContent := Content{
		"en-US": {Subject: "Code", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "Code"},
		"ja-JP": {Subject: "コード", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "コード"},
	}
	r, err := m.Create(i18n.WithLocale(t.Context(), "ja-JP"), CreateInput{
		TemplateID: "notice.ja",
		Names:      jaNames,
		Category:   "notification",
		Content:    jaContent,
	})
	if err != nil || r.Content["ja-JP"].Subject != "コード" || r.Name != "日本語通知" || !r.HasDraft {
		t.Fatalf("dynamic locale create: %+v %v", r, err)
	}
}

func TestCreateGetAndList(t *testing.T) {
	t.Parallel()
	m, store := testModule(t)
	dbtest.Exec(t, store, `DELETE FROM t_mail_template`)
	ctx := i18n.WithLocale(t.Context(), "en-US")

	created, err := m.Create(ctx, CreateInput{
		TemplateID: " notice.test ",
		Names:      Names{"zh-CN": " 测试模板 ", "en-US": " Test "},
		Category:   "notification",
		Content:    sampleContent(),
	})
	if err != nil || created.ID <= 0 || created.TemplateID != "notice.test" || created.Name != "Test" || created.Names["zh-CN"] != "测试模板" || !created.HasDraft {
		t.Fatalf("create: %+v %v", created, err)
	}
	if _, err := m.Create(ctx, CreateInput{TemplateID: "notice.test", Names: sampleNames(), Category: "notification", Content: sampleContent()}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate create = %v, want ErrDuplicate", err)
	}

	got, err := m.Get(i18n.WithLocale(ctx, "zh-CN"), created.ID)
	if err != nil || got.Content["zh-CN"].Subject != "验证码" || got.Name != "测试模板" {
		t.Fatalf("get: %+v %v", got, err)
	}
	if _, err := m.Get(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing get = %v", err)
	}

	// Create a second template with wildcard characters in its name to verify escaping.
	if _, err := m.Create(ctx, CreateInput{
		TemplateID: "security.pct",
		Names:      Names{"zh-CN": "安全100%_通知", "en-US": "Alert 100%_\\"},
		Category:   "security",
		Content:    sampleContent(),
	}); err != nil {
		t.Fatal(err)
	}

	page, err := m.List(ctx, ListInput{Q: "test", Category: "notification"})
	if err != nil || page.T != 1 || len(page.Items) != 1 || page.Items[0].Content != nil || page.Items[0].Name != "Test" {
		t.Fatalf("list: %+v %v", page, err)
	}
	escapedPage, err := m.List(ctx, ListInput{Q: "100%_\\"})
	if err != nil || escapedPage.T != 1 || escapedPage.Items[0].TemplateID != "security.pct" {
		t.Fatalf("escaped list: %+v %v", escapedPage, err)
	}
	out := int32(101)
	if page, err := m.List(ctx, ListInput{P: &out}); err != nil || page.T != 0 || len(page.Items) != 0 {
		t.Fatalf("out of range: %+v %v", page, err)
	}
	if _, err := m.List(ctx, ListInput{Category: "bad"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	for _, id := range []int64{-1, 0} {
		if _, err := m.Get(ctx, id); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
		if err := m.Delete(ctx, id); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	if _, err := m.Create(ctx, CreateInput{TemplateID: "INVALID", Names: sampleNames(), Category: "notification", Content: sampleContent()}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, CreateInput{TemplateID: "valid", Names: Names{}, Category: "notification", Content: sampleContent()}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestDraftPublicationHistoryAndDiscard(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	created, err := m.Create(ctx, CreateInput{
		TemplateID: "lifecycle.test",
		Names:      sampleNames(),
		Category:   "notification",
		Content:    sampleContent(),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Discarding draft on an unpublished template is rejected.
	yes, no := true, false
	otherNames := Names{"zh-CN": "其他", "en-US": "Other"}
	for _, input := range []UpdateInput{
		{},
		{Revision: 1},
		{Revision: created.Revision, DiscardDraft: &no},
		{Revision: created.Revision, DiscardDraft: &yes, Names: &otherNames},
		{Revision: created.Revision, DiscardDraft: &yes},
	} {
		if _, err := m.Update(ctx, created.ID, input); !errors.Is(err, ErrInvalid) {
			t.Fatalf("input %+v = %v, want ErrInvalid", input, err)
		}
	}

	// Publish version 1 with authenticated publisher identity.
	pubCtx := testRequest(t, newEmptyPostRequest()).Context()
	pub1, err := m.Publish(pubCtx, created.ID, PublishInput{Revision: created.Revision})
	if err != nil || pub1.PublishedVersion != 1 || pub1.HasDraft || pub1.Revision != created.Revision+1 {
		t.Fatalf("publish v1: %+v %v", pub1, err)
	}

	// Publishing without a draft fails with ErrConflict; stale revision also fails with ErrConflict.
	if _, err := m.Publish(ctx, created.ID, PublishInput{Revision: pub1.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatalf("publish without draft = %v", err)
	}
	if _, err := m.Publish(ctx, created.ID, PublishInput{Revision: pub1.Revision - 1}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale publish = %v", err)
	}

	// Save a draft change (names + category + content), then verify conflict on stale revision.
	nextNames, nextCategory, nextContent := Names{"zh-CN": "下一个", "en-US": "Next"}, "security", sampleContent()
	zh := nextContent["zh-CN"]
	zh.Subject = "新主题"
	nextContent["zh-CN"] = zh
	if _, err := m.Update(ctx, created.ID, UpdateInput{Revision: pub1.Revision - 1, Names: &nextNames}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale update = %v", err)
	}
	draft, err := m.Update(ctx, created.ID, UpdateInput{
		Revision: pub1.Revision,
		Names:    &nextNames,
		Category: &nextCategory,
		Content:  &nextContent,
	})
	if err != nil || !draft.HasDraft || draft.PublishedVersion != 1 || draft.Category != "security" || draft.Revision != pub1.Revision+1 {
		t.Fatalf("update draft: %+v %v", draft, err)
	}

	// Discard draft restores published version's names, category, and content.
	if _, err := m.Update(ctx, created.ID, UpdateInput{Revision: draft.Revision - 1, DiscardDraft: &yes}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale discard = %v", err)
	}
	restored, err := m.Update(ctx, created.ID, UpdateInput{Revision: draft.Revision, DiscardDraft: &yes})
	if err != nil || restored.HasDraft || restored.PublishedVersion != 1 || restored.Category != "notification" || restored.Names["en-US"] != "Test" || restored.Content["zh-CN"].Subject != "验证码" {
		t.Fatalf("discard draft: %+v %v", restored, err)
	}

	// Save another draft (names only -> aligns content to locales), then publish v2.
	draft2, err := m.Update(ctx, created.ID, UpdateInput{Revision: restored.Revision, Names: &nextNames, Category: &nextCategory})
	if err != nil || !draft2.HasDraft {
		t.Fatalf("draft2: %+v %v", draft2, err)
	}
	pub2, err := m.Publish(ctx, created.ID, PublishInput{Revision: draft2.Revision})
	if err != nil || pub2.PublishedVersion != 2 || pub2.HasDraft {
		t.Fatalf("publish v2: %+v %v", pub2, err)
	}

	// Incomplete draft cannot be published.
	incompleteNames := Names{"zh-CN": "仅中文"}
	incomplete, err := m.Update(ctx, created.ID, UpdateInput{Revision: pub2.Revision, Names: &incompleteNames})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Publish(ctx, created.ID, PublishInput{Revision: incomplete.Revision}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("publish incomplete = %v", err)
	}

	// Verify versions list and individual version snapshot.
	versions, err := m.Versions(ctx, created.ID)
	if err != nil || len(versions) != 2 || versions[0].Version != 2 || versions[1].Version != 1 || versions[1].PublishedBy != 7 {
		t.Fatalf("versions: %+v %v", versions, err)
	}
	v1, err := m.GetVersion(ctx, created.ID, 1)
	if err != nil || v1.Content == nil || v1.Names["en-US"] != "Test" || v1.PublishedBy != 7 {
		t.Fatalf("get version 1: %+v %v", v1, err)
	}
	if _, err := m.GetVersion(ctx, created.ID, 99); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing version = %v", err)
	}
	if _, err := m.Versions(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing template versions = %v", err)
	}
	for _, err := range []error{
		func() error { _, e := m.Publish(ctx, 0, PublishInput{}); return e }(),
		func() error { _, e := m.Versions(ctx, 0); return e }(),
		func() error { _, e := m.GetVersion(ctx, 0, 1); return e }(),
		func() error { _, e := m.GetVersion(ctx, created.ID, math.MaxInt32+1); return e }(),
	} {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid, got %v", err)
		}
	}

	// Delete removes template and subsequent delete returns ErrNotFound.
	if err := m.Delete(ctx, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete = %v", err)
	}
}

func TestPreviewExamplesAreOptionalButReturnObjects(t *testing.T) {
	t.Parallel()
	content := sampleContent()
	value := content["en-US"]
	value.PreviewValues = nil
	content["en-US"] = value
	normalizePreviewValues(content)
	if content["en-US"].PreviewValues == nil || content["zh-CN"].PreviewValues["code"] != "123456" {
		t.Fatal("preview values not normalized")
	}
}

func TestTemplateIDCanBeRenamedWithoutChangingRecordIdentity(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	first, err := m.Create(ctx, CreateInput{TemplateID: "order.created", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	published, err := m.Publish(ctx, first.ID, PublishInput{Revision: first.Revision})
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.Create(ctx, CreateInput{TemplateID: "order.other", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}

	// Renaming a published template with an authenticated request and no publishGuard fails closed.
	nextID := "  order.payment_success  "
	authCtx := testRequest(t, newEmptyPostRequest()).Context()
	if _, err := m.Update(authCtx, published.ID, UpdateInput{Revision: published.Revision, TemplateID: &nextID}); !errors.Is(err, authn.ErrPermissionGrantRequired) {
		t.Fatalf("authenticated rename without guard = %v, want ErrPermissionGrantRequired", err)
	}

	// Unauthenticated internal call without publishGuard renames template_id while keeping ID and published version.
	renamed, err := m.Update(ctx, published.ID, UpdateInput{Revision: published.Revision, TemplateID: &nextID})
	if err != nil || renamed.ID != published.ID || renamed.TemplateID != "order.payment_success" || renamed.PublishedVersion != 1 {
		t.Fatalf("rename: %+v %v", renamed, err)
	}
	for _, invalid := range []string{"", "UpperCase", "has space", strings.Repeat("a", 101)} {
		if _, err := m.Update(ctx, renamed.ID, UpdateInput{Revision: renamed.Revision, TemplateID: &invalid}); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid ID", invalid, err)
		}
	}
	dup := second.TemplateID
	if _, err := m.Update(ctx, renamed.ID, UpdateInput{Revision: renamed.Revision, TemplateID: &dup}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("duplicate rename = %v, want ErrDuplicate", err)
	}
}

func TestContentSizeLimits(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		limit int
		set   func(*Translation, int)
	}{
		{"HTML bytes", 200000, func(v *Translation, n int) { v.HTML = strings.Repeat("a", n) }},
		{"plain-text bytes", 100000, func(v *Translation, n int) { v.Text = strings.Repeat("a", n) }},
		{"preview key bytes", 100, func(v *Translation, n int) { v.PreviewValues = map[string]string{strings.Repeat("a", n): "sample"} }},
		{"preview value bytes", 10000, func(v *Translation, n int) { v.PreviewValues = map[string]string{"sample": strings.Repeat("a", n)} }},
		{"preview map entries", 100, func(v *Translation, n int) {
			v.PreviewValues = make(map[string]string, n)
			for i := 0; i < n; i++ {
				v.PreviewValues[fmt.Sprintf("key_%d", i)] = "sample"
			}
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, n := range []int{c.limit - 1, c.limit, c.limit + 1} {
				content := sampleContent()
				value := content["en-US"]
				c.set(&value, n)
				content["en-US"] = value
				err := validate(sampleNames(), "notification", content, []string{"zh-CN", "en-US"}, false)
				if n <= c.limit && err != nil {
					t.Errorf("size %d should be accepted: %v", n, err)
				}
				if n > c.limit && !errors.Is(err, ErrInvalid) {
					t.Errorf("size %d should be rejected: %v", n, err)
				}
			}
		})
	}
}

type stubPublishGuard struct {
	permErr      error
	checkErr     error
	verifyErr    error
	verifyCalled bool
}

func (s *stubPublishGuard) RequirePermissionEndpoint(context.Context, string, string) error {
	return s.permErr
}

func (s *stubPublishGuard) CheckSensitiveTarget(context.Context, string, string) error {
	return s.checkErr
}

func (s *stubPublishGuard) VerifySensitiveTarget(context.Context, string, string, []string, []string, []string) error {
	s.verifyCalled = true
	return s.verifyErr
}

func TestRenamingPublishedTemplateIDRequiresPublishGuard(t *testing.T) {
	t.Parallel()
	m, _ := testModule(t)
	ctx := t.Context()

	pubDraft, err := m.Create(ctx, CreateInput{TemplateID: "guard.published", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}
	published, err := m.Publish(ctx, pubDraft.ID, PublishInput{Revision: pubDraft.Revision})
	if err != nil {
		t.Fatal(err)
	}
	unpublished, err := m.Create(ctx, CreateInput{TemplateID: "guard.draft", Names: sampleNames(), Category: "notification", Content: sampleContent()})
	if err != nil {
		t.Fatal(err)
	}

	guard := &stubPublishGuard{verifyErr: errors.New("step-up verification failed")}
	m.SetPublishGuard(guard)
	newID := "renamed_template"

	// Stale revision fails before checking or consuming step-up credentials.
	if _, err := m.Update(ctx, published.ID, UpdateInput{Revision: published.Revision - 1, TemplateID: &newID}); !errors.Is(err, ErrConflict) || guard.verifyCalled {
		t.Fatalf("stale revision rename = %v (verifyCalled=%v), want ErrConflict without verify", err, guard.verifyCalled)
	}

	// Missing publish permission fails BEFORE step-up verification so credentials are never consumed.
	guard.permErr = errors.New("publish permission denied")
	if _, err := m.Update(ctx, published.ID, UpdateInput{Revision: published.Revision, TemplateID: &newID}); !errors.Is(err, guard.permErr) || guard.verifyCalled {
		t.Fatalf("published rename without publish permission = %v (verifyCalled=%v)", err, guard.verifyCalled)
	}

	// Published template rename denied before write transaction when step-up verification fails.
	guard.permErr = nil
	if _, err := m.Update(ctx, published.ID, UpdateInput{Revision: published.Revision, TemplateID: &newID}); !errors.Is(err, guard.verifyErr) || !guard.verifyCalled {
		t.Fatalf("published rename without step-up verification = %v (called=%v)", err, guard.verifyCalled)
	}

	// Published template rename denied when in-tx sensitive check fails.
	guard.verifyErr = nil
	guard.verifyCalled = false
	guard.checkErr = errors.New("step-up required")
	if _, err := m.Update(ctx, published.ID, UpdateInput{Revision: published.Revision, TemplateID: &newID}); !errors.Is(err, guard.checkErr) || !guard.verifyCalled {
		t.Fatalf("published rename without step-up check = %v (verifyCalled=%v)", err, guard.verifyCalled)
	}

	// Published template rename succeeds when both permission and sensitive check pass.
	guard.checkErr = nil
	guard.verifyCalled = false
	renamed, err := m.Update(ctx, published.ID, UpdateInput{Revision: published.Revision, TemplateID: &newID})
	if err != nil || renamed.TemplateID != newID || !guard.verifyCalled {
		t.Fatalf("published rename with guard = %+v %v (verifyCalled=%v)", renamed, err, guard.verifyCalled)
	}

	// Unpublished draft rename does NOT trigger publish guard.
	guard.verifyCalled = false
	guard.permErr = errors.New("should not be called for draft")
	draftNewID := "renamed_draft"
	if _, err := m.Update(ctx, unpublished.ID, UpdateInput{Revision: unpublished.Revision, TemplateID: &draftNewID}); err != nil || guard.verifyCalled {
		t.Fatalf("unpublished draft rename failed: %v (verifyCalled=%v)", err, guard.verifyCalled)
	}
}

func TestDatabaseFailurePropagation(t *testing.T) {
	t.Parallel()
	m := rawTestModule(t)
	ctx := t.Context()
	if _, err := m.Get(ctx, 1); err == nil {
		t.Fatal("expected Get error on raw schema")
	}
	if _, err := m.List(ctx, ListInput{}); err == nil {
		t.Fatal("expected List error on raw schema")
	}
	if _, err := m.Versions(ctx, 1); err == nil {
		t.Fatal("expected Versions error on raw schema")
	}
	if _, err := m.GetVersion(ctx, 1, 1); err == nil {
		t.Fatal("expected GetVersion error on raw schema")
	}
	if err := m.Delete(ctx, 1); err == nil {
		t.Fatal("expected Delete error on raw schema")
	}
}
