package metadata

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/authn"
	"{{ .Computed.module_name_final }}/internal/common/i18n"
	"{{ .Computed.module_name_final }}/internal/common/server"
	"{{ .Computed.module_name_final }}/internal/infra/db"
	"{{ .Computed.module_name_final }}/internal/modules/action"
	"{{ .Computed.module_name_final }}/internal/modules/localization"
)

var (
	ErrInvalid         = apperror.New("METADATA_INVALID", "invalid metadata")
	ErrNotFound        = apperror.New("METADATA_NOT_FOUND", "metadata not found")
	ErrVersionConflict = apperror.New("METADATA_VERSION_CONFLICT", "metadata version conflict")
	ErrGroupNotEmpty   = apperror.New("METADATA_GROUP_NOT_EMPTY", "only empty permission groups can be deleted")
)

type Revisions struct {
	Core    int32            `json:"core"`
	Scopes  map[string]int32 `json:"scopes"`
	Locales map[string]int32 `json:"locales"`
}

func (r Revisions) Equal(other Revisions) bool {
	return r.Core == other.Core && maps.Equal(r.Scopes, other.Scopes) && maps.Equal(r.Locales, other.Locales)
}

func (r Revisions) Clone() Revisions {
	return Revisions{
		Core:    r.Core,
		Scopes:  maps.Clone(r.Scopes),
		Locales: maps.Clone(r.Locales),
	}
}

type Document struct {
	SchemaVersion   int                          `json:"schema_version"`
	DefaultLocale   string                       `json:"default_locale"`
	Scopes          []localization.Scope         `json:"scopes"`
	Operations      []string                     `json:"operations"`
	GroupOrder      []string                     `json:"group_order"`
	GroupDefaults   map[string]bool              `json:"group_defaults,omitempty"`
	ResourceCatalog localization.ResourceCatalog `json:"resource_catalog"`
	Locales         []localization.Language      `json:"locales"`
	Messages        map[string]json.RawMessage   `json:"messages"`
	Metadata        json.RawMessage              `json:"metadata"`
}

type ScopeAccess struct {
	All    bool     `json:"all"`
	Scopes []string `json:"scopes"`
}

type Snapshot struct {
	Revisions   Revisions    `json:"revisions"`
	UpdatedAt   int64        `json:"updated_at"`
	Value       Document     `json:"value"`
	ScopeAccess *ScopeAccess `json:"scope_access,omitempty"`
}

type ResourceCatalogPatch struct {
	Resources map[string]json.RawMessage `json:"resources,omitempty"`
	Buttons   map[string]json.RawMessage `json:"buttons,omitempty"`
}

type PublishInput struct {
	ExpectedRevisions    *Revisions                 `json:"expected_revisions,omitempty"`
	DefaultLocale        *string                    `json:"default_locale,omitempty"`
	Scopes               *[]localization.Scope      `json:"scopes,omitempty"`
	GroupOrder           *[]string                  `json:"group_order,omitempty"`
	GroupDefaultsPatch   map[string]*bool           `json:"group_defaults_patch,omitempty"`
	ResourceCatalogPatch *ResourceCatalogPatch      `json:"resource_catalog_patch,omitempty"`
	Locales              *[]localization.Language   `json:"locales,omitempty"`
	MessagesPatch        map[string]json.RawMessage `json:"messages_patch,omitempty"`
	MetadataPatch        json.RawMessage            `json:"metadata_patch,omitempty"`
	GroupRenames         map[string]string          `json:"group_renames,omitempty"`
	ResourceRenames      map[string]string          `json:"resource_renames,omitempty"`
	FeatureRenames       map[string]string          `json:"feature_renames,omitempty"`
}

type catalogSource interface {
	Install([]byte) error
	Reset()
	CanonicalCatalog([]byte) ([]byte, error)
}

type coreRow struct {
	id              int64
	revision        int32
	updatedAt       int64
	schemaVersion   int
	defaultLocale   string
	operations      []string
	groupOrder      []string
	groupDefaults   json.RawMessage
	resourceCatalog json.RawMessage
	metadata        json.RawMessage
}

type scopeRow struct {
	id        int64
	revision  int32
	sort      int
	enabled   bool
	updatedAt int64
	key       string
	metadata  json.RawMessage
}

type localeRow struct {
	id        int64
	revision  int32
	sort      int
	enabled   bool
	updatedAt int64
	tag       string
	name      string
	messages  json.RawMessage
	metadata  json.RawMessage
}

type loadedState struct {
	core        coreRow
	scopes      []scopeRow
	locales     []localeRow
	snapshot    Snapshot
	combinedRaw []byte
}

type PermissionAdministration interface {
	authn.AllPermissionsPolicy
	authn.PermissionMutationPolicy
}

type publishGuardPolicy interface {
	RequireMetadataPublishAllowed(ctx context.Context, beforeCatalog, afterCatalog localization.Catalog, groupRenames, resourceRenames, featureRenames map[string]string) error
}

type Module struct {
	store               *db.Store
	catalogSource       catalogSource
	localizationGate    chan struct{}
	localizationEnabled bool
	hasLoadedRevisions  bool
	coreRevision        atomic.Int32
	lastRevisions       Revisions
	localizationRaw     []byte
	administration      PermissionAdministration
	permissionGroups    PermissionGroups
	resourcePermissions ResourcePermissions
}

func New(store *db.Store, catalog catalogSource) (*Module, error) {
	if store == nil {
		return nil, errors.New("metadata database store is required")
	}
	return &Module{
		store:            store,
		catalogSource:    catalog,
		localizationGate: make(chan struct{}, 1),
	}, nil
}

func (m *Module) SetPermissionAdministration(administration PermissionAdministration) {
	m.administration = administration
}

func (m *Module) Translator() i18n.Translator {
	if m == nil {
		return nil
	}
	translator, _ := m.catalogSource.(i18n.Translator)
	return translator
}

// LoadLocalization initializes runtime localization from t_system_metadata,
// t_system_scope and t_system_locale after migrations and before serving.
func (m *Module) LoadLocalization(ctx context.Context) error {
	return m.withLocalization(ctx, true)
}

// RefreshLocalization checks lightweight revision tokens first and reloads the
// full metadata snapshot only when a revision changed.
func (m *Module) RefreshLocalization(ctx context.Context) error {
	return m.withLocalization(ctx, false)
}

// RefreshCoreCatalogIfStale checks the singleton core metadata revision and reloads
// localization only when another replica or transaction committed a newer revision.
func (m *Module) RefreshCoreCatalogIfStale(ctx context.Context) error {
	if m == nil || m.catalogSource == nil {
		return nil
	}
	var rev int32
	err := m.store.SQL(ctx).QueryRow(ctx, `SELECT revision FROM t_system_metadata WHERE id = 1`).Scan(&rev)
	if errors.Is(err, pgx.ErrNoRows) {
		if m.coreRevision.Load() != 0 {
			return m.RefreshLocalization(ctx)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if rev == m.coreRevision.Load() {
		return nil
	}
	return m.RefreshLocalization(ctx)
}

func (m *Module) withLocalization(ctx context.Context, initialize bool) error {
	select {
	case m.localizationGate <- struct{}{}:
		defer func() { <-m.localizationGate }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if initialize {
		m.localizationEnabled = true
	}
	if !m.localizationEnabled || m.catalogSource == nil {
		return nil
	}
	return m.refreshLocalization(ctx, initialize)
}

func (m *Module) refreshLocalization(ctx context.Context, force bool) error {
	executor := m.store.SQL(ctx)
	if !force && m.hasLoadedRevisions {
		revs, err := loadRevisions(ctx, executor)
		if errors.Is(err, ErrNotFound) {
			m.catalogSource.Reset()
			m.localizationRaw = nil
			m.hasLoadedRevisions = false
			m.coreRevision.Store(0)
			return nil
		}
		if err != nil {
			return fmt.Errorf("load metadata revisions: %w", err)
		}
		if revs.Equal(m.lastRevisions) {
			return nil
		}
	}
	state, err := loadState(ctx, executor, false)
	if errors.Is(err, ErrNotFound) {
		m.catalogSource.Reset()
		m.localizationRaw = nil
		m.hasLoadedRevisions = false
		m.coreRevision.Store(0)
		return nil
	}
	if err != nil {
		return fmt.Errorf("load metadata localization: %w", err)
	}
	if bytes.Equal(m.localizationRaw, state.combinedRaw) {
		m.lastRevisions = state.snapshot.Revisions.Clone()
		m.coreRevision.Store(m.lastRevisions.Core)
		m.hasLoadedRevisions = true
		return nil
	}
	if err := m.catalogSource.Install(state.combinedRaw); err != nil {
		return fmt.Errorf("install metadata localization: %w", err)
	}
	m.localizationRaw = append([]byte(nil), state.combinedRaw...)
	m.lastRevisions = state.snapshot.Revisions.Clone()
	m.coreRevision.Store(m.lastRevisions.Core)
	m.hasLoadedRevisions = true
	return nil
}

const postWriteRefreshTimeout = 4 * time.Second

func (m *Module) refreshAfterWrite(ctx context.Context) {
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postWriteRefreshTimeout)
	defer cancel()
	if err := m.RefreshLocalization(refreshCtx); err != nil {
		slog.ErrorContext(refreshCtx, "metadata saved but localization refresh failed: "+err.Error(), "operation", "refresh_localization", "outcome", "failure", "db_committed", true, "error", err)
	}
}

func (m *Module) Get(ctx context.Context) (*Snapshot, error) {
	state, err := loadState(ctx, m.store.SQL(ctx), false)
	if err != nil {
		return nil, err
	}
	scopeKeys := make([]string, 0, len(state.snapshot.Value.Scopes))
	for _, scope := range state.snapshot.Value.Scopes {
		scopeKeys = append(scopeKeys, scope.Key)
	}
	all, allowed, ok, err := authn.CatalogScopeAccess(ctx, m.administration, scopeKeys)
	if err != nil {
		return nil, err
	}
	if ok {
		state.snapshot.ScopeAccess = &ScopeAccess{All: all, Scopes: allowed}
	}
	return &state.snapshot, nil
}

func (m *Module) Publish(ctx context.Context, input PublishInput) (*Snapshot, error) {
	if input.ExpectedRevisions == nil {
		return nil, ErrInvalid
	}
	var saved *Snapshot
	err := m.store.MutationTx(ctx, func(ctx context.Context) error {
		if err := authn.LockPermissionMutation(ctx, m.administration); err != nil {
			return err
		}
		if err := authn.RequireCatalogAdministration(ctx, m.administration); err != nil {
			return err
		}
		action.MarkPermissionMutation(ctx)
		executor := m.store.SQL(ctx)
		before, err := loadState(ctx, executor, true)
		if err != nil {
			return err
		}
		if scopes := publishAffectedScopes(ctx, before, input); len(scopes) > 0 {
			if err := authn.RequireScopeCatalogAdministration(ctx, m.administration, scopes); err != nil {
				return err
			}
		}
		if !before.snapshot.Revisions.Equal(*input.ExpectedRevisions) {
			return ErrVersionConflict
		}
		candidate, nextCombined, err := applyPublishPatch(before, input)
		if err != nil {
			return err
		}
		normalized, err := m.prepareCandidate(candidate, nextCombined)
		if err != nil {
			return err
		}
		if err := m.guardPublish(ctx, executor, before, candidate, normalized, input.GroupRenames, input.ResourceRenames, input.FeatureRenames); err != nil {
			return err
		}
		if err := persistDelta(ctx, executor, before, candidate); err != nil {
			return err
		}
		if err := m.migrateResourcePermissions(ctx, before.combinedRaw, normalized, input.ResourceRenames, input.FeatureRenames); err != nil {
			return err
		}
		if err := m.reconcilePermissionGroups(ctx, before.combinedRaw, normalized, input.GroupRenames); err != nil {
			return err
		}
		after, err := loadState(ctx, executor, false)
		if err != nil {
			return err
		}
		saved = &after.snapshot
		return nil
	})
	if err != nil {
		return nil, err
	}
	m.refreshAfterWrite(ctx)
	return saved, nil
}

func (m *Module) prepareCandidate(candidate *Document, combinedRaw []byte) ([]byte, error) {
	if server.JSONContainsNUL(candidate.Metadata) {
		return nil, ErrInvalid
	}
	if m.catalogSource != nil {
		canonical, err := m.catalogSource.CanonicalCatalog(combinedRaw)
		if err != nil {
			return nil, ErrInvalid
		}
		combinedRaw = canonical
	}
	catalog, err := localization.Parse(combinedRaw)
	if err != nil {
		return nil, ErrInvalid
	}
	for i := range candidate.Locales {
		candidate.Locales[i].Name = strings.TrimSpace(candidate.Locales[i].Name)
	}
	if len(catalog.Scopes) == 0 || len(catalog.EnabledScopes()) == 0 {
		return nil, ErrInvalid
	}
	type scopedPath struct{ scope, path string }
	owners := make(map[scopedPath]string)
	for resource, node := range catalog.ResourceCatalog.Resources {
		scope, _, _ := strings.Cut(resource, ":")
		for key, entry := range node.Entries {
			route := scopedPath{scope, entry.Path}
			if previous, exists := owners[route]; exists {
				return nil, fmt.Errorf("%w: menu path %q in scope %q is used by %s and %s", ErrInvalid, entry.Path, scope, previous, key)
			}
			owners[route] = key
		}
	}
	// Persist only enabled default groups; missing means false.
	sparseDefaults := make(map[string]bool)
	for group, enabled := range catalog.GroupDefaults {
		if enabled {
			sparseDefaults[group] = true
		}
	}
	if len(sparseDefaults) == 0 {
		candidate.GroupDefaults = nil
	} else {
		candidate.GroupDefaults = sparseDefaults
	}
	candidate.Operations = slices.Clone(catalog.Operations)
	candidate.ResourceCatalog = catalog.ResourceCatalog
	if candidate.GroupOrder == nil {
		candidate.GroupOrder = []string{}
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(combinedRaw, &doc); err != nil {
		return nil, ErrInvalid
	}
	if len(sparseDefaults) == 0 {
		delete(doc, "group_defaults")
	} else {
		rawDefaults, err := json.Marshal(sparseDefaults)
		if err != nil {
			return nil, ErrInvalid
		}
		doc["group_defaults"] = rawDefaults
	}
	finalCombined, err := json.Marshal(doc)
	if err != nil {
		return nil, ErrInvalid
	}
	return finalCombined, nil
}

func (m *Module) guardPublish(ctx context.Context, executor db.SQLExecutor, before *loadedState, candidate *Document, normalized []byte, groupRenames, resourceRenames, featureRenames map[string]string) error {
	groupsToCheckSet := make(map[string]struct{})
	for group, enabled := range candidate.GroupDefaults {
		if enabled && !before.snapshot.Value.GroupDefaults[group] {
			groupsToCheckSet[group] = struct{}{}
		}
	}
	for from, to := range groupRenames {
		if candidate.GroupDefaults[to] && !before.snapshot.Value.GroupDefaults[from] {
			groupsToCheckSet[from] = struct{}{}
		}
	}
	if len(groupsToCheckSet) > 0 {
		groupsToCheck := make([]string, 0, len(groupsToCheckSet))
		for group := range groupsToCheckSet {
			groupsToCheck = append(groupsToCheck, group)
		}
		sort.Strings(groupsToCheck)
		var hasWildcard bool
		if err := executor.QueryRow(ctx,
			`SELECT EXISTS(SELECT 1 FROM t_action WHERE action_group = ANY($1) AND COALESCE(config->>'permission_scope', '') = '*')`,
			groupsToCheck,
		).Scan(&hasWildcard); err != nil {
			return err
		}
		if hasWildcard {
			return ErrInvalid
		}
	}
	guard, ok := m.administration.(publishGuardPolicy)
	if !ok {
		return nil
	}
	beforeCatalog, err := localization.Parse(before.combinedRaw)
	if err != nil {
		return ErrInvalid
	}
	afterCatalog, err := localization.Parse(normalized)
	if err != nil {
		return ErrInvalid
	}
	if err := guard.RequireMetadataPublishAllowed(ctx, *beforeCatalog, *afterCatalog, groupRenames, resourceRenames, featureRenames); err != nil {
		if errors.Is(err, action.ErrInvalid) {
			return ErrInvalid
		}
		return err
	}
	return nil
}

func loadRevisions(ctx context.Context, executor db.SQLExecutor) (Revisions, error) {
	var revs Revisions
	var scopesRaw, localesRaw []byte
	err := executor.QueryRow(ctx, `SELECT revision,
		COALESCE((SELECT jsonb_object_agg(scope_key, revision) FROM t_system_scope), '{}'::jsonb),
		COALESCE((SELECT jsonb_object_agg(tag, revision) FROM t_system_locale), '{}'::jsonb)
		FROM t_system_metadata
		WHERE id = 1`).Scan(&revs.Core, &scopesRaw, &localesRaw)
	if errors.Is(err, pgx.ErrNoRows) {
		return Revisions{}, ErrNotFound
	}
	if err != nil {
		return Revisions{}, err
	}
	revs.Scopes = make(map[string]int32)
	if len(bytes.TrimSpace(scopesRaw)) > 0 {
		if err := json.Unmarshal(scopesRaw, &revs.Scopes); err != nil {
			return Revisions{}, fmt.Errorf("decode scope revisions: %w", err)
		}
	}
	revs.Locales = make(map[string]int32)
	if len(bytes.TrimSpace(localesRaw)) > 0 {
		if err := json.Unmarshal(localesRaw, &revs.Locales); err != nil {
			return Revisions{}, fmt.Errorf("decode locale revisions: %w", err)
		}
	}
	return revs, nil
}

type scopeSnapshotRow struct {
	ID        int64           `json:"id"`
	Revision  int32           `json:"revision"`
	Sort      int             `json:"sort"`
	Enabled   bool            `json:"enabled"`
	UpdatedAt int64           `json:"updated_at"`
	Key       string          `json:"scope_key"`
	Metadata  json.RawMessage `json:"metadata"`
}

type localeSnapshotRow struct {
	ID        int64           `json:"id"`
	Revision  int32           `json:"revision"`
	Sort      int             `json:"sort"`
	Enabled   bool            `json:"enabled"`
	UpdatedAt int64           `json:"updated_at"`
	Tag       string          `json:"tag"`
	Name      string          `json:"name"`
	Messages  json.RawMessage `json:"messages"`
	Metadata  json.RawMessage `json:"metadata"`
}

func loadState(ctx context.Context, executor db.SQLExecutor, forUpdate bool) (*loadedState, error) {
	if !forUpdate {
		return loadStateSnapshot(ctx, executor)
	}
	coreQuery := `SELECT id, revision, updated_at, schema_version, default_locale, operations, group_order, group_defaults, resource_catalog, metadata
		FROM t_system_metadata
		WHERE id = 1 FOR UPDATE`
	scopeQuery := `SELECT id, revision, sort, enabled, updated_at, scope_key, metadata
		FROM t_system_scope
		ORDER BY sort, scope_key FOR UPDATE`
	localeQuery := `SELECT id, revision, sort, enabled, updated_at, tag, name, messages, metadata
		FROM t_system_locale
		ORDER BY sort, tag FOR UPDATE`

	var core coreRow
	var groupDefaultsRaw, resourceCatalogRaw, metadataRaw []byte
	err := executor.QueryRow(ctx, coreQuery).Scan(
		&core.id, &core.revision, &core.updatedAt, &core.schemaVersion, &core.defaultLocale,
		&core.operations, &core.groupOrder, &groupDefaultsRaw, &resourceCatalogRaw, &metadataRaw,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	core.groupDefaults = append([]byte(nil), groupDefaultsRaw...)
	core.resourceCatalog = append([]byte(nil), resourceCatalogRaw...)
	core.metadata = append([]byte(nil), metadataRaw...)

	sRows, err := executor.Query(ctx, scopeQuery)
	if err != nil {
		return nil, err
	}
	scopes := make([]scopeRow, 0, 4)
	for sRows.Next() {
		var row scopeRow
		var meta []byte
		if err := sRows.Scan(&row.id, &row.revision, &row.sort, &row.enabled, &row.updatedAt, &row.key, &meta); err != nil {
			sRows.Close()
			return nil, err
		}
		row.metadata = append([]byte(nil), meta...)
		scopes = append(scopes, row)
	}
	sRows.Close()
	if err := sRows.Err(); err != nil {
		return nil, err
	}

	lRows, err := executor.Query(ctx, localeQuery)
	if err != nil {
		return nil, err
	}
	locales := make([]localeRow, 0, 4)
	for lRows.Next() {
		var row localeRow
		var msgRaw, meta []byte
		if err := lRows.Scan(&row.id, &row.revision, &row.sort, &row.enabled, &row.updatedAt, &row.tag, &row.name, &msgRaw, &meta); err != nil {
			lRows.Close()
			return nil, err
		}
		row.messages = append([]byte(nil), msgRaw...)
		row.metadata = append([]byte(nil), meta...)
		locales = append(locales, row)
	}
	lRows.Close()
	if err := lRows.Err(); err != nil {
		return nil, err
	}

	return assembleState(core, scopes, locales)
}

// loadStateSnapshot reads core, scopes and locales in one SQL statement so all
// three tables share a single PostgreSQL MVCC snapshot even without a transaction.
func loadStateSnapshot(ctx context.Context, executor db.SQLExecutor) (*loadedState, error) {
	var core coreRow
	var groupDefaultsRaw, resourceCatalogRaw, metadataRaw, scopesRaw, localesRaw []byte
	err := executor.QueryRow(ctx, `SELECT id, revision, updated_at, schema_version, default_locale, operations, group_order, group_defaults, resource_catalog, metadata,
		COALESCE((SELECT jsonb_agg(jsonb_build_object('id', s.id, 'revision', s.revision, 'sort', s.sort, 'enabled', s.enabled, 'updated_at', s.updated_at, 'scope_key', s.scope_key, 'metadata', s.metadata) ORDER BY s.sort, s.scope_key) FROM t_system_scope s), '[]'::jsonb),
		COALESCE((SELECT jsonb_agg(jsonb_build_object('id', l.id, 'revision', l.revision, 'sort', l.sort, 'enabled', l.enabled, 'updated_at', l.updated_at, 'tag', l.tag, 'name', l.name, 'messages', l.messages, 'metadata', l.metadata) ORDER BY l.sort, l.tag) FROM t_system_locale l), '[]'::jsonb)
		FROM t_system_metadata
		WHERE id = 1`).Scan(
		&core.id, &core.revision, &core.updatedAt, &core.schemaVersion, &core.defaultLocale,
		&core.operations, &core.groupOrder, &groupDefaultsRaw, &resourceCatalogRaw, &metadataRaw,
		&scopesRaw, &localesRaw,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	core.groupDefaults = append([]byte(nil), groupDefaultsRaw...)
	core.resourceCatalog = append([]byte(nil), resourceCatalogRaw...)
	core.metadata = append([]byte(nil), metadataRaw...)

	var decodedScopes []scopeSnapshotRow
	if len(bytes.TrimSpace(scopesRaw)) > 0 {
		if err := json.Unmarshal(scopesRaw, &decodedScopes); err != nil {
			return nil, fmt.Errorf("decode scopes snapshot: %w", err)
		}
	}
	scopes := make([]scopeRow, len(decodedScopes))
	for i, s := range decodedScopes {
		scopes[i] = scopeRow{
			id:        s.ID,
			revision:  s.Revision,
			sort:      s.Sort,
			enabled:   s.Enabled,
			updatedAt: s.UpdatedAt,
			key:       s.Key,
			metadata:  append([]byte(nil), s.Metadata...),
		}
	}

	var decodedLocales []localeSnapshotRow
	if len(bytes.TrimSpace(localesRaw)) > 0 {
		if err := json.Unmarshal(localesRaw, &decodedLocales); err != nil {
			return nil, fmt.Errorf("decode locales snapshot: %w", err)
		}
	}
	locales := make([]localeRow, len(decodedLocales))
	for i, l := range decodedLocales {
		locales[i] = localeRow{
			id:        l.ID,
			revision:  l.Revision,
			sort:      l.Sort,
			enabled:   l.Enabled,
			updatedAt: l.UpdatedAt,
			tag:       l.Tag,
			name:      l.Name,
			messages:  append([]byte(nil), l.Messages...),
			metadata:  append([]byte(nil), l.Metadata...),
		}
	}

	return assembleState(core, scopes, locales)
}

func assembleState(core coreRow, scopes []scopeRow, locales []localeRow) (*loadedState, error) {
	var rc localization.ResourceCatalog
	if err := json.Unmarshal(core.resourceCatalog, &rc); err != nil {
		return nil, fmt.Errorf("decode resource_catalog: %w", err)
	}
	var groupDefaults map[string]bool
	if len(bytes.TrimSpace(core.groupDefaults)) > 0 {
		if err := json.Unmarshal(core.groupDefaults, &groupDefaults); err != nil {
			return nil, fmt.Errorf("decode group_defaults: %w", err)
		}
	}
	if len(groupDefaults) == 0 {
		groupDefaults = nil
	}
	metaRaw := core.metadata
	if len(bytes.TrimSpace(metaRaw)) == 0 {
		metaRaw = json.RawMessage(`{}`)
	}

	revs := Revisions{
		Core:    core.revision,
		Scopes:  make(map[string]int32, len(scopes)),
		Locales: make(map[string]int32, len(locales)),
	}
	maxUpdatedAt := core.updatedAt

	scopeItems := make([]localization.Scope, 0, len(scopes))
	scopeKeys := make([]string, 0, len(scopes))
	disabledScopes := make([]string, 0)
	for _, s := range scopes {
		scopeItems = append(scopeItems, localization.Scope{Key: s.key, Enabled: s.enabled})
		scopeKeys = append(scopeKeys, s.key)
		if !s.enabled {
			disabledScopes = append(disabledScopes, s.key)
		}
		revs.Scopes[s.key] = s.revision
		if s.updatedAt > maxUpdatedAt {
			maxUpdatedAt = s.updatedAt
		}
	}

	localeItems := make([]localization.Language, 0, len(locales))
	messagesMap := make(map[string]json.RawMessage, len(locales))
	for _, l := range locales {
		localeItems = append(localeItems, localization.Language{Tag: l.tag, Name: l.name, Enabled: l.enabled})
		messagesMap[l.tag] = append(json.RawMessage(nil), l.messages...)
		revs.Locales[l.tag] = l.revision
		if l.updatedAt > maxUpdatedAt {
			maxUpdatedAt = l.updatedAt
		}
	}

	groupOrder := core.groupOrder
	if groupOrder == nil {
		groupOrder = []string{}
	}
	doc := Document{
		SchemaVersion:   core.schemaVersion,
		DefaultLocale:   core.defaultLocale,
		Scopes:          scopeItems,
		Operations:      slices.Clone(core.operations),
		GroupOrder:      slices.Clone(groupOrder),
		GroupDefaults:   groupDefaults,
		ResourceCatalog: rc,
		Locales:         localeItems,
		Messages:        messagesMap,
		Metadata:        metaRaw,
	}

	combinedRaw, err := buildCombinedCatalogJSON(doc, scopeKeys, disabledScopes)
	if err != nil {
		return nil, err
	}
	return &loadedState{
		core:    core,
		scopes:  scopes,
		locales: locales,
		snapshot: Snapshot{
			Revisions: revs,
			UpdatedAt: maxUpdatedAt,
			Value:     doc,
		},
		combinedRaw: combinedRaw,
	}, nil
}

func buildCombinedCatalogJSON(doc Document, scopeKeys, disabledScopes []string) ([]byte, error) {
	payload := map[string]any{
		"schema_version":   doc.SchemaVersion,
		"default_locale":   doc.DefaultLocale,
		"scopes":           scopeKeys,
		"operations":       doc.Operations,
		"group_order":      doc.GroupOrder,
		"resource_catalog": doc.ResourceCatalog,
		"locales":          doc.Locales,
		"messages":         doc.Messages,
	}
	if len(disabledScopes) > 0 {
		payload["disabled_scopes"] = disabledScopes
	}
	if len(doc.GroupDefaults) > 0 {
		payload["group_defaults"] = doc.GroupDefaults
	}
	return json.Marshal(payload)
}

func persistDelta(ctx context.Context, executor db.SQLExecutor, before *loadedState, next *Document) error {
	// 1. Upsert locales first so a newly added default_locale satisfies fk_system_metadata_default_locale.
	beforeLocales := make(map[string]localeRow, len(before.locales))
	for _, row := range before.locales {
		beforeLocales[row.tag] = row
	}
	keepLocales := make(map[string]struct{}, len(next.Locales))
	for idx, loc := range next.Locales {
		keepLocales[loc.Tag] = struct{}{}
		msgRaw := next.Messages[loc.Tag]
		if len(bytes.TrimSpace(msgRaw)) == 0 {
			msgRaw = json.RawMessage(`{}`)
		}
		if existing, ok := beforeLocales[loc.Tag]; ok {
			messagesChanged := !jsonEqual(existing.messages, msgRaw)
			if existing.name == loc.Name && existing.enabled == loc.Enabled && existing.sort == idx && !messagesChanged {
				continue
			}
			if messagesChanged {
				if _, err := executor.Exec(ctx,
					`UPDATE t_system_locale SET name = $1, enabled = $2, sort = $3, messages = $4::jsonb, revision = revision + 1, updated_at = `+db.NowMSExpr+` WHERE id = $5`,
					loc.Name, loc.Enabled, idx, string(msgRaw), existing.id,
				); err != nil {
					return err
				}
			} else {
				// Omit unchanged messages JSONB so PostgreSQL reuses its TOAST pointer.
				if _, err := executor.Exec(ctx,
					`UPDATE t_system_locale SET name = $1, enabled = $2, sort = $3, revision = revision + 1, updated_at = `+db.NowMSExpr+` WHERE id = $4`,
					loc.Name, loc.Enabled, idx, existing.id,
				); err != nil {
					return err
				}
			}
			continue
		}
		if _, err := executor.Exec(ctx,
			`INSERT INTO t_system_locale (sort, enabled, tag, name, messages) VALUES ($1, $2, $3, $4, $5::jsonb)`,
			idx, loc.Enabled, loc.Tag, loc.Name, string(msgRaw),
		); err != nil {
			return err
		}
	}

	// 2. Update only changed columns on t_system_metadata so unchanged TOAST blobs
	// (such as resource_catalog) keep their existing TOAST pointers without rewrites.
	nextDefaultsRaw := json.RawMessage(`{}`)
	if len(next.GroupDefaults) > 0 {
		var err error
		nextDefaultsRaw, err = json.Marshal(next.GroupDefaults)
		if err != nil {
			return err
		}
	}
	nextRCRaw, err := json.Marshal(next.ResourceCatalog)
	if err != nil {
		return err
	}
	nextMetaRaw := next.Metadata
	if len(bytes.TrimSpace(nextMetaRaw)) == 0 {
		nextMetaRaw = json.RawMessage(`{}`)
	}
	sets := make([]string, 0, 9)
	args := make([]any, 0, 9)
	addSet := func(expr string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf(expr, len(args)))
	}
	if before.core.defaultLocale != next.DefaultLocale {
		addSet("default_locale = $%d", next.DefaultLocale)
	}
	if !slices.Equal(before.core.operations, next.Operations) {
		addSet("operations = $%d", next.Operations)
	}
	if !slices.Equal(before.core.groupOrder, next.GroupOrder) {
		groupOrder := next.GroupOrder
		if groupOrder == nil {
			groupOrder = []string{}
		}
		addSet("group_order = $%d", groupOrder)
	}
	if !jsonEqual(before.core.groupDefaults, nextDefaultsRaw) {
		addSet("group_defaults = $%d::jsonb", string(nextDefaultsRaw))
	}
	if !jsonEqual(before.core.resourceCatalog, nextRCRaw) {
		addSet("resource_catalog = $%d::jsonb", string(nextRCRaw))
	}
	if !jsonEqual(before.core.metadata, nextMetaRaw) {
		addSet("metadata = $%d::jsonb", string(nextMetaRaw))
	}
	coreChanged := len(sets) > 0
	if coreChanged {
		sets = append(sets, "revision = revision + 1", "updated_at = "+db.NowMSExpr)
		args = append(args, before.core.id)
		query := fmt.Sprintf("UPDATE t_system_metadata SET %s WHERE id = $%d", strings.Join(sets, ", "), len(args))
		if _, err := executor.Exec(ctx, query, args...); err != nil {
			return err
		}
	}

	// 3. Delete removed locales after default_locale has been updated.
	removedLocales := make([]string, 0)
	for tag := range beforeLocales {
		if _, keep := keepLocales[tag]; !keep {
			removedLocales = append(removedLocales, tag)
		}
	}
	sort.Strings(removedLocales)
	for _, tag := range removedLocales {
		if _, err := executor.Exec(ctx, `DELETE FROM t_system_locale WHERE id = $1`, beforeLocales[tag].id); err != nil {
			return err
		}
	}

	// 4. Sync t_system_scope rows.
	beforeScopes := make(map[string]scopeRow, len(before.scopes))
	for _, row := range before.scopes {
		beforeScopes[row.key] = row
	}
	keepScopes := make(map[string]struct{}, len(next.Scopes))
	for idx, sc := range next.Scopes {
		keepScopes[sc.Key] = struct{}{}
		if existing, ok := beforeScopes[sc.Key]; ok {
			if existing.enabled == sc.Enabled && existing.sort == idx {
				continue
			}
			if _, err := executor.Exec(ctx,
				`UPDATE t_system_scope SET enabled = $1, sort = $2, revision = revision + 1, updated_at = `+db.NowMSExpr+` WHERE id = $3`,
				sc.Enabled, idx, existing.id,
			); err != nil {
				return err
			}
			continue
		}
		if _, err := executor.Exec(ctx,
			`INSERT INTO t_system_scope (sort, enabled, scope_key) VALUES ($1, $2, $3)`,
			idx, sc.Enabled, sc.Key,
		); err != nil {
			return err
		}
	}
	removedScopes := make([]string, 0)
	for key := range beforeScopes {
		if _, keep := keepScopes[key]; !keep {
			removedScopes = append(removedScopes, key)
		}
	}
	sort.Strings(removedScopes)
	for _, key := range removedScopes {
		if _, err := executor.Exec(ctx, `DELETE FROM t_system_scope WHERE id = $1`, beforeScopes[key].id); err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23503" {
				return ErrInvalid
			}
			return err
		}
	}

	return nil
}
