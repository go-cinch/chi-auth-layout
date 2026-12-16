package msg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"{{ .Computed.module_name_final }}/internal/common/apperror"
	"{{ .Computed.module_name_final }}/internal/common/pagination"
	"{{ .Computed.module_name_final }}/internal/common/report"
	"{{ .Computed.module_name_final }}/internal/infra/db"
)

var (
	ErrInvalid   = apperror.New("MSG_INVALID", "invalid message fields")
	ErrRecipient = apperror.New("MSG_INVALID_RECIPIENT", "provide 1-1000 existing recipient ids for a targeted message")
	ErrNotFound  = apperror.New("MSG_NOT_FOUND", "message not found")
)

type Message struct {
	selectedFields report.Fields
	Summary        string      `json:"summary,omitempty"`
	ID             int64       `json:"id"`
	CreatedAt      int64       `json:"created_at"`
	UpdatedAt      int64       `json:"updated_at"`
	Title          string      `json:"title"`
	Content        string      `json:"content"`
	Type           string      `json:"type"`
	Scope          string      `json:"scope"`
	SenderID       *int64      `json:"sender_id"`
	PublishedAt    int64       `json:"published_at"`
	ExpiredAt      *int64      `json:"expired_at"`
	WithdrawnAt    *int64      `json:"withdrawn_at"`
	ReadAt         *int64      `json:"read_at"`
	RecipientIDs   []int64     `json:"recipient_ids,omitempty"`
	Recipients     []Recipient `json:"recipients,omitempty"`
}

type CreateInput struct {
	requestKey   string
	Title        string  `json:"title"`
	Content      string  `json:"content"`
	Type         string  `json:"type"`
	Scope        string  `json:"scope"`
	RecipientIDs []int64 `json:"recipient_ids"`
	ExpiredAt    *int64  `json:"expired_at"`
}

type ListInput struct {
	ID       *int64
	Fields   report.Fields
	Query    string
	Page     *int32
	PageSize *int32
	Read     *bool
	Type     string
	Scope    string
}

type ListResult struct {
	Items    []Message `json:"items"`
	Total    int64     `json:"t"`
	Page     int32     `json:"p"`
	PageSize int32     `json:"s"`
}

type Recipient struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Code     string `json:"code"`
}

type RecipientOption struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

type Module struct {
	store                  *db.Store
	limits                 pagination.Limits
	broadcastExpiryDays    int
	expiredRetentionDays   int
	withdrawnRetentionDays int
	expireStatusInterval   time.Duration
}

func New(store *db.Store, limits pagination.Limits) *Module {
	return &Module{
		store:                  store,
		limits:                 limits,
		broadcastExpiryDays:    defaultBroadcastExpiryDays,
		expiredRetentionDays:   defaultExpiredRetentionDays,
		withdrawnRetentionDays: defaultWithdrawnRetentionDays,
		expireStatusInterval:   defaultExpireStatusInterval,
	}
}

func (m *Module) SetExpireStatusInterval(interval time.Duration) {
	if interval <= 0 {
		interval = 0
	} else if interval < time.Second {
		interval = time.Second
	}
	m.expireStatusInterval = interval
}

func (m *Module) SetBroadcastExpiryDays(days int) {
	if days < 1 {
		days = defaultBroadcastExpiryDays
	}
	m.broadcastExpiryDays = days
}

func (m *Module) broadcastExpiryMS() int64 {
	days := m.broadcastExpiryDays
	if days < 1 {
		days = defaultBroadcastExpiryDays
	}
	return int64(days) * (24 * time.Hour).Milliseconds()
}

// PostgreSQL supplies one Unix-millisecond instant per statement, including statements issued
// after transaction locks are acquired. Application clocks never define visibility.
const (
	messageTime                = "(FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint)"
	defaultBroadcastExpiryDays = 90
)

// All recipient operations use this same visibility predicate. Deleted states are
// retained so a broadcast cannot reappear, withdrawn messages are excluded from
// both branches, and users created later do not see old broadcasts.
// Embedding the broadcast receipt LEFT JOIN inside branch 1 lets branch 2 expose
// delivery.read_at and delivery.deleted_at directly so PostgreSQL pushes unread
// predicates onto idx_msg_recipient_unread without joining t_msg_recipient twice.
const inboxFrom = ` FROM (
 SELECT b.id, b.created_at, b.updated_at, b.title, b.content, b.type, b.scope, b.sender_id, b.published_at, b.expired_at, b.withdrawn_at, r.read_at, r.deleted_at
 FROM t_msg b
 JOIN t_user u ON u.id = $1
 LEFT JOIN t_msg_recipient r ON r.msg_id = b.id AND r.user_id = $1
 WHERE b.scope = 1 AND b.withdrawn_at IS NULL AND b.published_at >= u.created_at
 UNION ALL
 SELECT target.id, target.created_at, target.updated_at, target.title, target.content, target.type, target.scope, target.sender_id, target.published_at, target.expired_at, target.withdrawn_at, delivery.read_at, delivery.deleted_at
 FROM t_msg_recipient delivery
 JOIN t_msg target ON target.id = delivery.msg_id
 WHERE delivery.user_id = $1 AND target.scope = 2 AND target.withdrawn_at IS NULL
) m
 WHERE (m.expired_at IS NULL OR m.expired_at > ` + messageTime + `)`

const columns = `m.id, m.created_at, m.updated_at, m.title, m.content, m.type, m.scope, m.sender_id, m.published_at, m.expired_at, m.withdrawn_at`

type scanner interface{ Scan(...any) error }

func scanMessage(row scanner) (Message, error) {
	var value Message
	var created, updated, published int64
	var expired, withdrawn, read pgtype.Int8
	err := row.Scan(&value.ID, &created, &updated, &value.Title, &value.Content, scanMsgType(&value.Type), scanMsgScope(&value.Scope), &value.SenderID, &published, &expired, &withdrawn, &read)
	value.CreatedAt, value.UpdatedAt, value.PublishedAt = created, updated, published
	if expired.Valid {
		n := expired.Int64
		value.ExpiredAt = &n
	}
	if withdrawn.Valid {
		n := withdrawn.Int64
		value.WithdrawnAt = &n
	}
	if read.Valid {
		n := read.Int64
		value.ReadAt = &n
	}
	return value, err
}

func sendPayloadHash(input CreateInput) ([]byte, error) {
	normalized := input
	if len(input.RecipientIDs) > 0 {
		normalized.RecipientIDs = slices.Clone(input.RecipientIDs)
		slices.Sort(normalized.RecipientIDs)
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(payload)
	return sum[:], nil
}

func (m *Module) lookupByRequestKey(ctx context.Context, executor db.SQLExecutor, senderID int64, requestKey string, hash []byte) (int64, error) {
	var id int64
	var storedHash []byte
	var withdrawn pgtype.Int8
	err := executor.QueryRow(ctx, `SELECT id, payload_hash, withdrawn_at FROM t_msg WHERE sender_id = $1 AND request_key = $2`, senderID, requestKey).Scan(&id, &storedHash, &withdrawn)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !bytes.Equal(storedHash, hash) {
		return 0, apperror.DuplicateRequest
	}
	if withdrawn.Valid {
		return 0, ErrNotFound
	}
	return id, nil
}

func (m *Module) Create(ctx context.Context, senderID int64, input CreateInput) (*Message, error) {
	input.Title, input.Content = strings.TrimSpace(input.Title), strings.TrimSpace(input.Content)
	typeCode, typeOK := msgTypeCode(input.Type)
	scopeCode, scopeOK := msgScopeCode(input.Scope)
	if senderID <= 0 || input.Title == "" || strings.ContainsRune(input.Title, 0) || utf8.RuneCountInString(input.Title) > 200 || input.Content == "" || strings.ContainsRune(input.Content, 0) || utf8.RuneCountInString(input.Content) > 20000 || !typeOK || !scopeOK {
		return nil, ErrInvalid
	}
	var expiry any
	if input.ExpiredAt != nil {
		if *input.ExpiredAt <= 0 || *input.ExpiredAt > 253402300799999 {
			return nil, ErrInvalid
		}
		expiry = *input.ExpiredAt
	}
	ids := make([]int64, 0, len(input.RecipientIDs))
	seen := make(map[int64]bool)
	if (input.Scope == "all" && len(input.RecipientIDs) != 0) || (input.Scope == "targeted" && (len(input.RecipientIDs) == 0 || len(input.RecipientIDs) > 1000)) {
		return nil, ErrRecipient
	}
	for _, id := range input.RecipientIDs {
		if id <= 0 {
			return nil, ErrRecipient
		}
		if !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	slices.Sort(ids)
	input.RecipientIDs = ids

	var requestKeyArg, payloadHashArg any
	var hash []byte
	if input.requestKey != "" {
		var err error
		hash, err = sendPayloadHash(input)
		if err != nil {
			return nil, fmt.Errorf("create message: %w", err)
		}
		existingID, err := m.lookupByRequestKey(ctx, m.store.SQL(ctx), senderID, input.requestKey, hash)
		if err != nil {
			return nil, fmt.Errorf("create message: %w", err)
		}
		if existingID != 0 {
			value, err := m.GetSent(ctx, existingID)
			if err != nil {
				return nil, fmt.Errorf("create message: %w", err)
			}
			return value, nil
		}
		requestKeyArg = input.requestKey
		payloadHashArg = hash
	}

	insertSQL := `INSERT INTO t_msg (created_at, updated_at, title, content, type, scope, sender_id, published_at, expired_at, request_key, payload_hash)
 SELECT ` + messageTime + `, ` + messageTime + `, $1, $2, $3, $4::smallint, $5, ` + messageTime + `,
 COALESCE($6::bigint, CASE WHEN $4::smallint = 1::smallint THEN ` + messageTime + ` + $9::bigint ELSE NULL END), $7, $8
 WHERE $6::bigint IS NULL OR ($6 > ` + messageTime + ` AND ($4::smallint <> 1::smallint OR $6 <= ` + messageTime + ` + $9::bigint))
 ON CONFLICT (sender_id, request_key) WHERE sender_id IS NOT NULL AND request_key IS NOT NULL DO NOTHING
 RETURNING id, published_at`

	broadcastExpiryMS := m.broadcastExpiryMS()
	var value *Message
	var err error
	if input.Scope == "all" {
		err = m.store.MutationTx(ctx, func(ctx context.Context) error {
			if err := m.lockBroadcastState(ctx); err != nil {
				return err
			}
			executor := m.store.SQL(ctx)
			var id, published int64
			err := executor.QueryRow(ctx, insertSQL, input.Title, input.Content, typeCode, scopeCode, senderID, expiry, requestKeyArg, payloadHashArg, broadcastExpiryMS).Scan(&id, &published)
			if errors.Is(err, pgx.ErrNoRows) {
				if input.requestKey != "" {
					existingID, lookupErr := m.lookupByRequestKey(ctx, executor, senderID, input.requestKey, hash)
					if lookupErr != nil {
						return lookupErr
					}
					if existingID != 0 {
						value, err = m.GetSent(ctx, existingID)
						return err
					}
				}
				return ErrInvalid
			}
			if err != nil {
				return err
			}
			if err := m.bumpBroadcastState(ctx); err != nil {
				return err
			}
			value, err = m.GetSent(ctx, id)
			return err
		})
	} else {
		lockUsers := slices.Clone(ids)
		if !seen[senderID] {
			lockUsers = append(lockUsers, senderID)
			slices.Sort(lockUsers)
		}
		err = m.statusTxWithUsers(ctx, lockUsers, ids, func(ctx context.Context) error {
			if err := m.refreshDueStatus(ctx, ids); err != nil {
				return err
			}
			executor := m.store.SQL(ctx)
			var id, published int64
			err := executor.QueryRow(ctx, insertSQL, input.Title, input.Content, typeCode, scopeCode, senderID, expiry, requestKeyArg, payloadHashArg, broadcastExpiryMS).Scan(&id, &published)
			if errors.Is(err, pgx.ErrNoRows) {
				if input.requestKey != "" {
					existingID, lookupErr := m.lookupByRequestKey(ctx, executor, senderID, input.requestKey, hash)
					if lookupErr != nil {
						return lookupErr
					}
					if existingID != 0 {
						value, err = m.GetSent(ctx, existingID)
						return err
					}
				}
				return ErrInvalid
			}
			if err != nil {
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "23503" {
					return ErrNotFound
				}
				return err
			}
			result, err := executor.Exec(ctx, `INSERT INTO t_msg_recipient (msg_id, user_id) SELECT $1, id FROM t_user WHERE id = ANY($2) ORDER BY id`, id, ids)
			if err != nil {
				return err
			}
			if result.RowsAffected() != int64(len(ids)) {
				return ErrRecipient
			}
			if err := m.addStatus(ctx, ids, published, expiry); err != nil {
				return err
			}
			value, err = m.GetSent(ctx, id)
			return err
		})
	}
	if err != nil {
		return nil, fmt.Errorf("create message: %w", err)
	}
	return value, nil
}

func (m *Module) Get(ctx context.Context, userID, id int64) (*Message, error) {
	if userID <= 0 || id <= 0 {
		return nil, ErrInvalid
	}
	value, err := scanMessage(m.store.SQL(ctx).QueryRow(ctx, `SELECT `+columns+`, m.read_at`+inboxFrom+` AND m.deleted_at IS NULL AND m.id = $2`, userID, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &value, nil
}

func (m *Module) GetSent(ctx context.Context, id int64) (*Message, error) {
	if id <= 0 {
		return nil, ErrInvalid
	}
	value, err := scanMessage(m.store.SQL(ctx).QueryRow(ctx, `SELECT `+columns+`, NULL::bigint FROM t_msg m WHERE m.id = $1 AND m.withdrawn_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := m.loadRecipients(ctx, &value, nil); err != nil {
		return nil, err
	}
	return &value, nil
}

func validType(value string) bool { return value == "system" || value == "notice" }

func validScope(value string) bool { return value == "all" || value == "targeted" }

func (m *Module) List(ctx context.Context, userID int64, input ListInput) (*ListResult, error) {
	if userID <= 0 {
		return nil, ErrInvalid
	}
	return m.listMessages(ctx, userID, input, false)
}

func (m *Module) ListSent(ctx context.Context, input ListInput) (*ListResult, error) {
	return m.listMessages(ctx, 0, input, true)
}

func (m *Module) listMessages(ctx context.Context, userID int64, input ListInput, sent bool) (*ListResult, error) {
	if err := input.Fields.Validate(listFields...); err != nil {
		return nil, err
	}
	if input.ID != nil && *input.ID <= 0 {
		return nil, ErrInvalid
	}
	if (input.Type != "" && !validType(input.Type)) || (input.Scope != "" && !validScope(input.Scope)) || (sent && input.Read != nil) || strings.ContainsRune(input.Query, 0) {
		return nil, ErrInvalid
	}
	page, size, inRange := m.limits.Normalize(input.Page, input.PageSize)
	value := &ListResult{Items: make([]Message, 0), Page: page, PageSize: size}
	if !inRange {
		return value, nil
	}
	from, selected := inboxFrom+` AND m.deleted_at IS NULL`, columns+`, m.read_at`
	args := []any{userID}
	if sent {
		from, selected, args = ` FROM t_msg m WHERE m.withdrawn_at IS NULL`, columns+`, NULL::bigint`, []any{}
	}
	if input.ID != nil {
		args = append(args, *input.ID)
		from += fmt.Sprintf(" AND m.id = $%d", len(args))
	}
	if strings.TrimSpace(input.Query) != "" {
		escaped := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.TrimSpace(input.Query)) + "%"
		args = append(args, escaped)
		from += fmt.Sprintf(" AND (m.title ILIKE $%d ESCAPE '!' OR m.content ILIKE $%d ESCAPE '!')", len(args), len(args))
	}
	if input.Read != nil {
		if *input.Read {
			from += ` AND m.read_at IS NOT NULL`
		} else {
			from += ` AND m.read_at IS NULL`
		}
	}
	if input.Type != "" {
		typeCode, _ := msgTypeCode(input.Type)
		args = append(args, typeCode)
		from += fmt.Sprintf(" AND m.type = $%d", len(args))
	}
	if input.Scope != "" {
		scopeCode, _ := msgScopeCode(input.Scope)
		args = append(args, scopeCode)
		from += fmt.Sprintf(" AND m.scope = $%d", len(args))
	}
	if err := m.store.SQL(ctx).QueryRow(ctx, `SELECT COUNT(*)`+from, args...).Scan(&value.Total); err != nil {
		return nil, err
	}
	offset := int64(page-1) * int64(size)
	if offset >= value.Total {
		return value, nil
	}
	args = append(args, size, offset)
	if input.Fields != nil {
		build := func(item *Message, fields report.Fields) report.Projection {
			// read_at is user-specific; sent records have no personal receipt.
			projection := listProjection(item, fields)
			if !sent {
				projection.Replace("NULL::bigint", "m.read_at")
			}
			return projection
		}
		items, err := report.ReadRecords(ctx, m.store.SQL(ctx), input.Fields, build, from+fmt.Sprintf(` ORDER BY m.published_at DESC, m.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
		value.Items = items
		return value, err
	}
	rows, err := m.store.SQL(ctx).Query(ctx, `SELECT `+selected+from+fmt.Sprintf(` ORDER BY m.published_at DESC, m.id DESC LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		item, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		value.Items = append(value.Items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return value, nil
}

// Receipt writes and persisted statistics commit together. Locking precedes the
// mutation so concurrent sends/reads cannot overwrite a newer aggregate.
func (m *Module) Read(ctx context.Context, userID, id int64) error {
	if userID <= 0 || id <= 0 {
		return ErrInvalid
	}
	return m.statusTx(ctx, []int64{userID}, func(ctx context.Context) error {
		result, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_msg_recipient (msg_id, user_id, read_at)
 SELECT m.id, $1, `+messageTime+inboxFrom+` AND m.deleted_at IS NULL AND m.id = $2
 ON CONFLICT (msg_id, user_id) DO UPDATE SET read_at = COALESCE(t_msg_recipient.read_at, EXCLUDED.read_at), updated_at = EXCLUDED.read_at
 WHERE t_msg_recipient.deleted_at IS NULL`, userID, id)
		if err := affected(result, err); err != nil {
			return err
		}
		return m.refreshStatus(ctx, []int64{userID}, false)
	})
}

var errAlreadyDeleted = errors.New("message already deleted")

func (m *Module) Delete(ctx context.Context, userID, id int64) error {
	if userID <= 0 || id <= 0 {
		return ErrInvalid
	}
	err := m.statusTx(ctx, []int64{userID}, func(ctx context.Context) error {
		result, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_msg_recipient (msg_id, user_id, deleted_at)
 SELECT m.id, $1, `+messageTime+inboxFrom+` AND m.deleted_at IS NULL AND m.id = $2
 ON CONFLICT (msg_id, user_id) DO UPDATE SET deleted_at = COALESCE(t_msg_recipient.deleted_at, EXCLUDED.deleted_at), updated_at = EXCLUDED.deleted_at
 WHERE t_msg_recipient.deleted_at IS NULL`, userID, id)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 {
			var alreadyDeleted bool
			if err := m.store.SQL(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1`+inboxFrom+` AND m.deleted_at IS NOT NULL AND m.id = $2)`, userID, id).Scan(&alreadyDeleted); err != nil {
				return err
			}
			if alreadyDeleted {
				return errAlreadyDeleted
			}
			return ErrNotFound
		}
		return m.refreshStatus(ctx, []int64{userID}, false)
	})
	if errors.Is(err, errAlreadyDeleted) {
		return nil
	}
	return err
}

func (m *Module) ReadAll(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return ErrInvalid
	}
	return m.statusTx(ctx, []int64{userID}, func(ctx context.Context) error {
		_, err := m.store.SQL(ctx).Exec(ctx, `INSERT INTO t_msg_recipient (msg_id, user_id, read_at)
 SELECT m.id, $1, `+messageTime+inboxFrom+` AND m.deleted_at IS NULL AND m.read_at IS NULL
 ORDER BY m.id
 ON CONFLICT (msg_id, user_id) DO UPDATE SET read_at = COALESCE(t_msg_recipient.read_at, EXCLUDED.read_at), updated_at = EXCLUDED.read_at
 WHERE t_msg_recipient.deleted_at IS NULL`, userID)
		if err != nil {
			return err
		}
		return m.refreshStatus(ctx, []int64{userID}, false)
	})
}

// DeleteSent soft-withdraws the published message for everyone by setting withdrawn_at
// and purges its t_msg_recipient rows so withdrawn records never linger in unread indexes.
// Broadcast withdrawals advance the O(1) broadcast version anchor; targeted withdrawals
// lock and refresh only the affected recipients.
func (m *Module) DeleteSent(ctx context.Context, id int64) error {
	if id <= 0 {
		return ErrInvalid
	}
	return m.store.MutationTx(ctx, func(ctx context.Context) error {
		executor := m.store.SQL(ctx)
		var scopeCode int16
		err := executor.QueryRow(ctx, `UPDATE t_msg
 SET withdrawn_at = `+messageTime+`, updated_at = `+messageTime+`
 WHERE id = $1 AND withdrawn_at IS NULL
 RETURNING scope`, id).Scan(&scopeCode)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		const deleteMessageRecipientsSQL = `WITH doomed AS (
 SELECT msg_id, user_id FROM t_msg_recipient WHERE msg_id = $1 ORDER BY msg_id, user_id FOR UPDATE
) DELETE FROM t_msg_recipient r USING doomed WHERE r.msg_id = doomed.msg_id AND r.user_id = doomed.user_id`
		if scopeCode == msgScopeAll {
			if _, err := executor.Exec(ctx, deleteMessageRecipientsSQL, id); err != nil {
				return err
			}
			return m.advanceBroadcastState(ctx)
		}
		rows, err := executor.Query(ctx, `SELECT user_id FROM t_msg_recipient WHERE msg_id = $1 ORDER BY user_id`, id)
		if err != nil {
			return err
		}
		var recipients []int64
		for rows.Next() {
			var userID int64
			if err := rows.Scan(&userID); err != nil {
				rows.Close()
				return err
			}
			recipients = append(recipients, userID)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(recipients) == 0 {
			return nil
		}
		// Lock t_user (FOR KEY SHARE) before t_user_msg_status (FOR UPDATE) to keep lock
		// order aligned with statusTx and user deletion.
		userRows, err := executor.Query(ctx, `SELECT id FROM t_user WHERE id = ANY($1) ORDER BY id FOR KEY SHARE`, recipients)
		if err != nil {
			return err
		}
		for userRows.Next() {
		}
		userRows.Close()
		if err := userRows.Err(); err != nil {
			return err
		}
		lockRows, err := executor.Query(ctx, `SELECT user_id FROM t_user_msg_status WHERE user_id = ANY($1) ORDER BY user_id FOR UPDATE`, recipients)
		if err != nil {
			return err
		}
		var existing []int64
		for lockRows.Next() {
			var userID int64
			if err := lockRows.Scan(&userID); err != nil {
				lockRows.Close()
				return err
			}
			existing = append(existing, userID)
		}
		lockRows.Close()
		if err := lockRows.Err(); err != nil {
			return err
		}
		if _, err := executor.Exec(ctx, deleteMessageRecipientsSQL, id); err != nil {
			return err
		}
		if len(existing) == 0 {
			return nil
		}
		return m.refreshStatus(ctx, existing, false)
	})
}

func affected(result pgconn.CommandTag, err error) error {
	if err != nil {
		return err
	}
	if result.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (m *Module) RecipientOptions(ctx context.Context, query string) ([]RecipientOption, error) {
	query = strings.TrimSpace(query)
	if strings.ContainsRune(query, 0) || utf8.RuneCountInString(query) > 64 {
		return nil, ErrInvalid
	}
	rows, err := m.store.SQL(ctx).Query(ctx, `SELECT id, username FROM t_user WHERE ($1 = '' OR position(lower($1) in username) > 0) ORDER BY id LIMIT 50`, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]RecipientOption, 0)
	for rows.Next() {
		var item RecipientOption
		if err := rows.Scan(&item.ID, &item.Username); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}
