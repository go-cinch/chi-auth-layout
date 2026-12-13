package tests

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/mailtemplate"
)

func TestMailTemplateDraftPublicationPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	module := mailtemplate.New(store, limits)
	content := mailtemplate.Content{"zh-CN": {Subject: "通知", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "通知", PreviewValues: map[string]string{"code": "123456"}}, "en-US": {Subject: "Notice", HTML: "<p>\x7b\x7bcode\x7d\x7d</p>", Text: "Notice"}}
	names := mailtemplate.Names{"zh-CN": "测试通知", "en-US": "Notice"}
	r, err := module.Create(t.Context(), mailtemplate.CreateInput{TemplateID: "test.notice", Names: names, Category: "notification", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	var publishedIsNull bool
	if err := store.DB.QueryRow(t.Context(), `SELECT published_version IS NULL FROM t_mail_template WHERE id=$1`, r.ID).Scan(&publishedIsNull); err != nil || !publishedIsNull {
		t.Fatalf("expected NULL published_version before publish, got %v (%v)", publishedIsNull, err)
	}
	if _, err := module.Create(t.Context(), mailtemplate.CreateInput{TemplateID: "test.notice", Names: mailtemplate.Names{"zh-CN": "重复", "en-US": "Duplicate"}, Category: "notification", Content: content}); !errors.Is(err, mailtemplate.ErrDuplicate) {
		t.Fatal(err)
	}
	published, err := module.Publish(t.Context(), r.ID, mailtemplate.PublishInput{Revision: r.Revision})
	if err != nil {
		t.Fatal(err)
	}
	var draftIsNull bool
	if err := store.DB.QueryRow(t.Context(), `SELECT draft_content IS NULL FROM t_mail_template WHERE id=$1`, r.ID).Scan(&draftIsNull); err != nil || !draftIsNull {
		t.Fatalf("expected NULL draft_content after publish, got %v (%v)", draftIsNull, err)
	}
	// List resolves and searches by current request language.
	enCtx := i18n.WithLocale(t.Context(), "en-US")
	zhCtx := i18n.WithLocale(t.Context(), "zh-CN")
	enList, err := module.List(enCtx, mailtemplate.ListInput{Q: "Notice"})
	if err != nil || len(enList.Items) == 0 || enList.Items[0].Name != "Notice" {
		t.Fatalf("en-US list: %+v %v", enList, err)
	}
	enSearchZh, err := module.List(enCtx, mailtemplate.ListInput{Q: "测试通知"})
	if err != nil || enSearchZh.T != 0 {
		t.Fatalf("en-US search should not match zh-CN name: %+v %v", enSearchZh, err)
	}
	zhList, err := module.List(zhCtx, mailtemplate.ListInput{Q: "测试通知"})
	if err != nil || zhList.T != 1 || zhList.Items[0].Name != "测试通知" {
		t.Fatalf("zh-CN list: %+v %v", zhList, err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var group sync.WaitGroup
	for i := 0; i < 2; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			edited := mailtemplate.Names{"zh-CN": "已编辑", "en-US": "Edited"}
			_, err := module.Update(t.Context(), r.ID, mailtemplate.UpdateInput{Revision: published.Revision, Names: &edited})
			results <- err
		}()
	}
	close(start)
	group.Wait()
	close(results)
	success, conflicts := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, mailtemplate.ErrConflict) {
			conflicts++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("writers: %d successes, %d conflicts", success, conflicts)
	}
	version, err := module.GetVersion(enCtx, r.ID, 1)
	if err != nil || version.Name != "Notice" || !reflect.DeepEqual(version.Names, names) {
		t.Fatal(version, err)
	}
	current, err := module.Get(t.Context(), r.ID)
	if err != nil || !current.HasDraft || current.PublishedVersion != 1 {
		t.Fatal(current, err)
	}
	discard := true
	restored, err := module.Update(enCtx, r.ID, mailtemplate.UpdateInput{Revision: current.Revision, DiscardDraft: &discard})
	if err != nil || restored.HasDraft || restored.PublishedVersion != 1 || restored.Revision != current.Revision+1 || restored.Name != version.Name || !reflect.DeepEqual(restored.Names, version.Names) || !reflect.DeepEqual(restored.Content, version.Content) {
		t.Fatalf("discard: %+v %v", restored, err)
	}
	if err := store.DB.QueryRow(t.Context(), `SELECT draft_content IS NULL FROM t_mail_template WHERE id=$1`, r.ID).Scan(&draftIsNull); err != nil || !draftIsNull {
		t.Fatalf("expected NULL draft_content after discard, got %v (%v)", draftIsNull, err)
	}
	history, err := module.Versions(t.Context(), r.ID)
	if err != nil || len(history) != 1 {
		t.Fatal("discard changed publication history", err)
	}
	if _, err = module.Update(t.Context(), r.ID, mailtemplate.UpdateInput{Revision: current.Revision, DiscardDraft: &discard}); !errors.Is(err, mailtemplate.ErrConflict) {
		t.Fatal("stale discard accepted", err)
	}
	if err := module.Delete(t.Context(), r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := module.GetVersion(t.Context(), r.ID, 1); !errors.Is(err, mailtemplate.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestMailTemplateMutationsRecordSuccessfulWrites(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	module := mailtemplate.New(store, limits)
	recorded := 0
	ctx := db.WithMutationRecorder(t.Context(), nil, func(tx context.Context) error {
		if store.SQL(tx) == store.DB {
			t.Fatal("recorder escaped write transaction")
		}
		recorded++
		return nil
	})
	content := mailtemplate.Content{"zh-CN": {Subject: "通知", HTML: "<p>测试</p>"}, "en-US": {Subject: "Notice", HTML: "<p>Test</p>"}}
	r, err := module.Create(ctx, mailtemplate.CreateInput{TemplateID: "test.recorded", Names: mailtemplate.Names{"zh-CN": "已记录"}, Category: "notification", Content: content})
	if err != nil {
		t.Fatal(err)
	}
	// Publishing a single-locale draft name must fail until all enabled locales are filled.
	if _, err = module.Publish(ctx, r.ID, mailtemplate.PublishInput{Revision: r.Revision}); !errors.Is(err, mailtemplate.ErrInvalid) {
		t.Fatalf("expected ErrInvalid when publishing partial names, got %v", err)
	}
	updatedNames := mailtemplate.Names{"zh-CN": "已更新", "en-US": "Updated"}
	r, err = module.Update(ctx, r.ID, mailtemplate.UpdateInput{Revision: r.Revision, Names: &updatedNames})
	if err != nil {
		t.Fatal(err)
	}
	r, err = module.Publish(ctx, r.ID, mailtemplate.PublishInput{Revision: r.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = module.Update(ctx, r.ID, mailtemplate.UpdateInput{Revision: 1, Names: &updatedNames}); !errors.Is(err, mailtemplate.ErrConflict) {
		t.Fatal(err)
	}
	if err = module.Delete(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	if recorded != 4 {
		t.Fatalf("recorded %d operations, want 4 successful writes", recorded)
	}
}

type dynamicMailLocales struct {
	defaultLocale string
	enabled       []string
}

func (d dynamicMailLocales) DefaultLocale() string    { return d.defaultLocale }
func (d dynamicMailLocales) EnabledLocales() []string { return d.enabled }

func TestMailTemplateSchemaConstraintsAndForeignKeyPostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, _ := pagination.New(100, 100)
	module := mailtemplate.New(store, limits)
	module.SetLocales(dynamicMailLocales{defaultLocale: "en-US", enabled: []string{"en-US", "ja-JP"}})
	ctx := t.Context()

	// Dynamic non-zh-CN locales are persisted and published cleanly.
	content := mailtemplate.Content{
		"en-US": {Subject: "Welcome", HTML: "<p>Hello</p>", Text: "Hello"},
		"ja-JP": {Subject: "ようこそ", HTML: "<p>こんにちは</p>", Text: "こんにちは"},
	}
	created, err := module.Create(ctx, mailtemplate.CreateInput{
		TemplateID: "test.dynamic_locales",
		Names:      mailtemplate.Names{"en-US": "Dynamic Locales", "ja-JP": "動的ロケール"},
		Category:   "notification",
		Content:    content,
	})
	if err != nil || created.PublishedVersion != 0 {
		t.Fatalf("create dynamic locales template: %+v %v", created, err)
	}
	published, err := module.Publish(ctx, created.ID, mailtemplate.PublishInput{Revision: created.Revision})
	if err != nil || published.PublishedVersion != 1 {
		t.Fatalf("publish dynamic locales template: %+v %v", published, err)
	}
	subject, _, html, err := module.RenderPublished(ctx, "test.dynamic_locales", "ja-JP", nil)
	if err != nil || subject != "ようこそ" || html != `<div lang="ja-JP"><p>こんにちは</p></div>` {
		t.Fatalf("render dynamic locale: %q %q %v", subject, html, err)
	}

	// Foreign key rejects dangling published_version references.
	_, err = store.DB.Exec(ctx, `UPDATE t_mail_template SET published_version = 99 WHERE id = $1`, created.ID)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" || pgErr.ConstraintName != "fk_mail_template_published_version" {
		t.Fatalf("expected fk_mail_template_published_version violation, got %v", err)
	}

	// Foreign key rejects deleting the active published version directly.
	_, err = store.DB.Exec(ctx, `DELETE FROM t_mail_template_version WHERE template_pk = $1 AND version = 1`, created.ID)
	pgErr = nil
	if !errors.As(err, &pgErr) || pgErr.Code != "23503" || pgErr.ConstraintName != "fk_mail_template_published_version" {
		t.Fatalf("expected fk_mail_template_published_version on version delete, got %v", err)
	}

	// Structural JSONB CHECK rejects empty/malformed/oversized/header-injected names.
	for _, invalid := range []string{
		`{}`,
		`{"en-US":""}`,
		`{"bad locale":"Name"}`,
		`{"en-US":123}`,
		`{"en-US":"` + strings.Repeat("n", 101) + `"}`,
		`{"en-US":"Line1\nLine2"}`,
		`[]`,
	} {
		_, err = store.DB.Exec(ctx, `UPDATE t_mail_template SET names = $2::jsonb WHERE id = $1`, created.ID, invalid)
		pgErr = nil
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "ck_mail_template_names" {
			t.Fatalf("expected ck_mail_template_names for %s, got %v", invalid, err)
		}
	}

	// Structural JSONB CHECK rejects empty/malformed/header-injected content or bad preview_values keys.
	for _, invalid := range []string{
		`{}`,
		`{"bad locale":{"subject":"S","html":"<p>H</p>","text":"T"}}`,
		`{"en-US":{"subject":123,"html":"<p>H</p>","text":"T"}}`,
		`{"en-US":{"subject":"S\r\nBcc:evil@example.com","html":"<p>H</p>","text":"T"}}`,
		`{"en-US":{"subject":"S","html":"<p>H</p>"}}`,
		`{"en-US":{"subject":"S","html":"<p>H</p>","text":"T","preview_values":{"code":123}}}`,
		`{"en-US":{"subject":"S","html":"<p>H</p>","text":"T","preview_values":{"bad key":"v"}}}`,
	} {
		_, err = store.DB.Exec(ctx, `UPDATE t_mail_template SET draft_content = $2::jsonb WHERE id = $1`, created.ID, invalid)
		pgErr = nil
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "ck_mail_template_draft_content" {
			t.Fatalf("expected ck_mail_template_draft_content for %s, got %v", invalid, err)
		}
	}

	// Published snapshots require every locale name, subject, and html to be non-empty.
	_, err = store.DB.Exec(ctx, `UPDATE t_mail_template_version SET names = '{"en-US":"Ok","ja-JP":""}'::jsonb WHERE template_pk = $1 AND version = 1`, created.ID)
	pgErr = nil
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "ck_mail_template_version_names" {
		t.Fatalf("expected ck_mail_template_version_names for partial published names, got %v", err)
	}
	for _, invalidPublished := range []string{
		`{"en-US":{"subject":"   ","html":"<p>H</p>","text":"T"}}`,
		`{"en-US":{"subject":"S","html":"   ","text":"T"}}`,
	} {
		_, err = store.DB.Exec(ctx, `UPDATE t_mail_template_version SET content = $2::jsonb WHERE template_pk = $1 AND version = 1`, created.ID, invalidPublished)
		pgErr = nil
		if !errors.As(err, &pgErr) || pgErr.Code != "23514" || pgErr.ConstraintName != "ck_mail_template_version_content" {
			t.Fatalf("expected ck_mail_template_version_content for %s, got %v", invalidPublished, err)
		}
	}

	// Deleting the parent template still cascades cleanly under the deferred FK.
	if err := module.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete published template with deferred FK: %v", err)
	}
}
