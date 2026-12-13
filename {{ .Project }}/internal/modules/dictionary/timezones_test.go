package dictionary

import (
	"encoding/json"
	"errors"
	"testing"

	"{{ .Computed.module_name_final }}/internal/infra/db/dbtest"
)

func TestCatalog(t *testing.T) {
	t.Parallel()
	baseline := seedTimezones(t)
	if len(baseline.Items) != 36 || baseline.Items[0].Value != "Asia/Shanghai" {
		t.Fatal(baseline)
	}
	for _, raw := range []string{`null`, `{}`, `{"items":null}`, `{"items":[],"offset":8}`, `{"items":[]} {}`} {
		if _, err := ParseTimezoneCatalog([]byte(raw)); err == nil {
			t.Fatal(raw)
		}
	}
	for _, change := range []func(*TimezoneOption){
		func(o *TimezoneOption) { o.Value = "Local" },
		func(o *TimezoneOption) { o.Value = "+08:00" },
		func(o *TimezoneOption) { o.Value = "" },
		func(o *TimezoneOption) { o.Value = "Asia/Invalid" },
		func(o *TimezoneOption) { o.Name = map[string]string{"zh-CN": "上海"} },
		func(o *TimezoneOption) { o.Region = "invalid" },
	} {
		value := seedTimezones(t)
		change(&value.Items[0])
		raw, _ := json.Marshal(value)
		if _, err := ParseTimezoneCatalog(raw); err == nil {
			t.Fatal(string(raw))
		}
	}
	duplicate := seedTimezones(t)
	duplicate.Items = append(duplicate.Items, duplicate.Items[0])
	raw, _ := json.Marshal(duplicate)
	if _, err := ParseTimezoneCatalog(raw); err == nil {
		t.Fatal("duplicate accepted")
	}
	baseline.Items[0].Sort = 999
	baseline.Items[1].Enabled = false
	baseline.Items[3].Sort = -1
	result := availableTimezones(baseline)
	if len(result.Items) != 35 || result.Items[0].Value != "Asia/Taipei" || result.Items[len(result.Items)-1].Value != "Asia/Shanghai" {
		t.Fatal(result)
	}
	if len(baseline.Items) != 36 {
		t.Fatal("mutated input")
	}
	empty, err := ParseTimezoneCatalog([]byte(`{"items":[]}`))
	if err != nil || availableTimezones(empty).Items == nil {
		t.Fatal(empty, err)
	}
}

func seedTimezones(t *testing.T) TimezoneCatalog {
	t.Helper()
	value, err := ParseTimezoneCatalog(dictionarySeed(t, TimezoneDictionaryKey))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestTimezoneOptions(t *testing.T) {
	t.Parallel()
	m, _, store := newTestModule(t)
	ctx := t.Context()

	// Seeded catalog is readable directly from migrated PostgreSQL.
	result, err := m.TimezoneOptions(ctx)
	if err != nil || len(result.Items) != 36 || result.Items[0].Value != "Asia/Shanghai" {
		t.Fatalf("seeded timezones: %+v %v", result, err)
	}

	// Disabling an entry filters it out.
	value := seedTimezones(t)
	value.Items[1].Enabled = false
	raw, _ := json.Marshal(value)
	dbtest.Exec(t, store, `UPDATE t_dictionary SET value = $1::jsonb WHERE dictionary_key = $2`, string(raw), TimezoneDictionaryKey)
	result, err = m.TimezoneOptions(ctx)
	if err != nil || len(result.Items) != 35 || result.Items[0].Value != "Asia/Shanghai" {
		t.Fatalf("filtered timezones: %+v %v", result, err)
	}

	// Disabled dictionary returns ErrRequiredDisabled.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET enabled = FALSE WHERE dictionary_key = $1`, TimezoneDictionaryKey)
	if _, err := m.TimezoneOptions(ctx); !errors.Is(err, ErrRequiredDisabled) {
		t.Fatalf("disabled timezone dictionary: %v", err)
	}

	// Invalid catalog payload returns a parse error.
	dbtest.Exec(t, store, `UPDATE t_dictionary SET enabled = TRUE, value = '{}'::jsonb WHERE dictionary_key = $1`, TimezoneDictionaryKey)
	if _, err := m.TimezoneOptions(ctx); err == nil {
		t.Fatal("invalid catalog accepted")
	}

	// Missing dictionary returns ErrRequiredMissing.
	dbtest.Exec(t, store, `DELETE FROM t_dictionary WHERE dictionary_key = $1`, TimezoneDictionaryKey)
	if _, err := m.TimezoneOptions(ctx); !errors.Is(err, ErrRequiredMissing) {
		t.Fatalf("missing timezone dictionary: %v", err)
	}

	// Database error propagates.
	rawModule, _, _ := newTestModuleWithStore(t, dbtest.OpenRaw(t))
	if _, err := rawModule.TimezoneOptions(ctx); err == nil {
		t.Fatal("database error suppressed")
	}

	if err := m.prepareValue(&Dictionary{Key: TimezoneDictionaryKey, Value: raw}); err != nil {
		t.Fatal(err)
	}
	if err := m.prepareValue(&Dictionary{Key: TimezoneDictionaryKey, Value: json.RawMessage(`{}`)}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}
