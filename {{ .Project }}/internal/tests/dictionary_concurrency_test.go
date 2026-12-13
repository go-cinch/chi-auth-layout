package tests

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/modules/dictionary"
)

func TestDictionaryConditionalUpdatePostgres(t *testing.T) {
	t.Parallel()
	store := permissionDatabase(t)
	limits, err := pagination.New(100, 100)
	if err != nil {
		t.Fatal(err)
	}
	module, err := dictionary.New(store, dictionary.NewMemoryValueCache(), testDictionaryCacheTTL, limits)
	if err != nil {
		t.Fatal(err)
	}
	original := json.RawMessage("{\"a\":1,\"b\":2}")
	value, err := module.Create(t.Context(), dictionary.CreateDictionaryInput{Key: "CONCURRENT_TEST", Name: "Concurrent test", Value: original})
	if err != nil {
		t.Fatal(err)
	}
	next := json.RawMessage("{\"a\":2,\"b\":2}")
	updatedFirst, err := module.Update(t.Context(), value.ID, dictionary.UpdateDictionaryInput{Value: next, ExpectedRevision: &value.Revision})
	if err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	for i := range 2 {
		go func() {
			<-start
			candidate := json.RawMessage(fmt.Sprintf("{\"winner\":%d}", i))
			rev := updatedFirst.Revision
			_, err := module.Update(t.Context(), value.ID, dictionary.UpdateDictionaryInput{Value: candidate, ExpectedRevision: &rev})
			results <- err
		}()
	}
	close(start)
	successes, conflicts := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			successes++
		case errors.Is(err, dictionary.ErrVersionConflict):
			conflicts++
		default:
			t.Fatalf("conditional update failed: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d; expected exactly one writer", successes, conflicts)
	}
	listed, err := module.List(t.Context(), dictionary.ListDictionariesInput{Key: value.Key})
	if err != nil || len(listed.Items) != 1 {
		t.Fatalf("list dictionary = %+v, %v", listed, err)
	}
	saved := listed.Items[0]
	var winner map[string]int
	if err := json.Unmarshal(saved.Value, &winner); err != nil {
		t.Fatal(err)
	}
	if number, ok := winner["winner"]; !ok || number < 0 || number > 1 {
		t.Fatalf("unexpected winner: %s", saved.Value)
	}

	nullValue := json.RawMessage("null")
	staleRev := updatedFirst.Revision
	if _, err := module.Update(t.Context(), value.ID, dictionary.UpdateDictionaryInput{Value: nullValue, ExpectedRevision: &staleRev}); !errors.Is(err, dictionary.ErrVersionConflict) {
		t.Fatalf("stale expected_revision: got %v, want version conflict", err)
	}
	updated, err := module.Update(t.Context(), value.ID, dictionary.UpdateDictionaryInput{Value: nullValue, ExpectedRevision: &saved.Revision})
	if err != nil {
		t.Fatal(err)
	}
	if string(updated.Value) != "null" {
		t.Fatalf("stored value = %s, want JSON null", updated.Value)
	}
	if _, err := module.Update(t.Context(), value.ID, dictionary.UpdateDictionaryInput{Value: next, ExpectedRevision: &updated.Revision}); err != nil {
		t.Fatalf("conditional update from JSON null: %v", err)
	}
}
