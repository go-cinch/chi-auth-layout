-- +migrate Up
-- Catalog consumers resolve labels through t_system_locale and permission topology through t_system_metadata / t_system_scope.
CREATE TABLE t_system_locale (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    revision INTEGER NOT NULL DEFAULT 1,
    sort INTEGER NOT NULL DEFAULT 0,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    tag VARCHAR(32) NOT NULL,
    name VARCHAR(100) NOT NULL,
    messages JSONB NOT NULL DEFAULT '{}'::jsonb,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT uk_system_locale_tag UNIQUE (tag),
    CONSTRAINT ck_system_locale_revision CHECK (revision > 0),
    CONSTRAINT ck_system_locale_sort CHECK (sort >= 0),
    CONSTRAINT ck_system_locale_tag CHECK (tag ~ '^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$'),
    CONSTRAINT ck_system_locale_name CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    CONSTRAINT ck_system_locale_messages CHECK (JSONB_TYPEOF(messages) = 'object'),
    CONSTRAINT ck_system_locale_metadata CHECK (JSONB_TYPEOF(metadata) = 'object')
);

COMMENT ON TABLE t_system_locale IS 'System localization languages and message bundles isolated from ordinary dictionaries';

COMMENT ON COLUMN t_system_locale.created_at IS 'Locale creation time in Unix milliseconds';

COMMENT ON COLUMN t_system_locale.updated_at IS 'Last locale or message update time in Unix milliseconds';

COMMENT ON COLUMN t_system_locale.revision IS 'Optimistic concurrency token incremented on every locale or message change';

COMMENT ON COLUMN t_system_locale.sort IS 'Zero-based ascending display order for locales';

COMMENT ON COLUMN t_system_locale.enabled IS 'Whether this locale is selectable for runtime localization';

COMMENT ON COLUMN t_system_locale.tag IS 'Canonical BCP 47 language tag such as zh-CN or en-US';

COMMENT ON COLUMN t_system_locale.messages IS 'Structured localization messages containing backend and frontend namespaces';

COMMENT ON COLUMN t_system_locale.metadata IS 'Extensible locale-level metadata object';

CREATE TABLE t_system_scope (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    revision INTEGER NOT NULL DEFAULT 1,
    sort INTEGER NOT NULL DEFAULT 0,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    scope_key VARCHAR(32) NOT NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT uk_system_scope_key UNIQUE (scope_key),
    CONSTRAINT ck_system_scope_revision CHECK (revision > 0),
    CONSTRAINT ck_system_scope_sort CHECK (sort >= 0),
    CONSTRAINT ck_system_scope_key CHECK (scope_key ~ '^[a-z][a-z0-9_-]*$'),
    CONSTRAINT ck_system_scope_metadata CHECK (JSONB_TYPEOF(metadata) = 'object')
);

COMMENT ON TABLE t_system_scope IS 'Registered permission scopes with display order and editor visibility toggle';

COMMENT ON COLUMN t_system_scope.created_at IS 'Scope creation time in Unix milliseconds';

COMMENT ON COLUMN t_system_scope.updated_at IS 'Last scope update time in Unix milliseconds';

COMMENT ON COLUMN t_system_scope.revision IS 'Optimistic concurrency token incremented on every scope change';

COMMENT ON COLUMN t_system_scope.sort IS 'Zero-based ascending display order for scopes';

COMMENT ON COLUMN t_system_scope.enabled IS 'Whether this scope is shown in permission editors; disabling preserves existing grants and runtime authorization';

COMMENT ON COLUMN t_system_scope.scope_key IS 'Stable scope identifier such as admin, h5, mini or app';

COMMENT ON COLUMN t_system_scope.metadata IS 'Extensible scope-level metadata object';

CREATE TABLE t_system_metadata (
    id BIGINT PRIMARY KEY DEFAULT 1,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    revision INTEGER NOT NULL DEFAULT 1,
    schema_version SMALLINT NOT NULL DEFAULT 2,
    default_locale VARCHAR(32) NOT NULL,
    operations TEXT[] NOT NULL,
    group_order TEXT[] NOT NULL DEFAULT '{}'::text[],
    group_defaults JSONB NOT NULL DEFAULT '{}'::jsonb,
    resource_catalog JSONB NOT NULL DEFAULT '{"resources":{},"buttons":{}}'::jsonb,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT ck_system_metadata_singleton CHECK (id = 1),
    CONSTRAINT ck_system_metadata_revision CHECK (revision > 0),
    CONSTRAINT ck_system_metadata_schema_version CHECK (schema_version > 0),
    CONSTRAINT fk_system_metadata_default_locale FOREIGN KEY (default_locale) REFERENCES t_system_locale (tag) ON DELETE RESTRICT,
    CONSTRAINT ck_system_metadata_operations CHECK (
        array_ndims(operations) = 1
        AND array_length(operations, 1) > 0
        AND array_position(operations, NULL) IS NULL
        AND array_position(operations, '') IS NULL
    ),
    CONSTRAINT ck_system_metadata_group_order CHECK (
        array_ndims(group_order) IS NULL
        OR (array_ndims(group_order) = 1 AND array_position(group_order, NULL) IS NULL AND array_position(group_order, '') IS NULL)
    ),
    CONSTRAINT ck_system_metadata_shapes CHECK (
        JSONB_TYPEOF(group_defaults) = 'object'
        AND JSONB_TYPEOF(resource_catalog) = 'object'
        AND JSONB_TYPEOF(metadata) = 'object'
    )
);

COMMENT ON TABLE t_system_metadata IS 'Singleton system metadata holding permission resource topology, group configuration and global defaults';

COMMENT ON COLUMN t_system_metadata.created_at IS 'Metadata creation time in Unix milliseconds';

COMMENT ON COLUMN t_system_metadata.updated_at IS 'Last core metadata update time in Unix milliseconds';

COMMENT ON COLUMN t_system_metadata.revision IS 'Optimistic concurrency token incremented on every core metadata change';

COMMENT ON COLUMN t_system_metadata.schema_version IS 'Metadata schema version';

COMMENT ON COLUMN t_system_metadata.default_locale IS 'Default enabled locale tag referencing t_system_locale.tag';

COMMENT ON COLUMN t_system_metadata.operations IS 'Supported resource operation names in display order';

COMMENT ON COLUMN t_system_metadata.group_order IS 'Ordered permission group words across scopes';

COMMENT ON COLUMN t_system_metadata.group_defaults IS 'Sparse boolean map of default-assigned permission groups';

COMMENT ON COLUMN t_system_metadata.resource_catalog IS 'Permission resource tree and feature endpoint bindings';

COMMENT ON COLUMN t_system_metadata.metadata IS 'Extensible system-level metadata object';

CREATE INDEX idx_system_metadata_default_locale ON t_system_metadata (default_locale);

-- +migrate StatementBegin
CREATE FUNCTION action_scoped_keys_valid(keys JSONB, required_scope TEXT, key_pattern TEXT)
RETURNS BOOLEAN
LANGUAGE SQL IMMUTABLE
AS $$
    SELECT COALESCE(JSONB_TYPEOF(keys) = 'array', FALSE)
        AND NOT EXISTS (
            SELECT 1
            FROM JSONB_ARRAY_ELEMENTS(
                CASE WHEN JSONB_TYPEOF(keys) = 'array' THEN keys ELSE '[]'::JSONB END
            ) AS item(key_value)
            WHERE (
                JSONB_TYPEOF(key_value) = 'string'
                AND (key_value #>> '{}') ~ key_pattern
                AND SPLIT_PART(key_value #>> '{}', ':', 1) = required_scope
            ) IS NOT TRUE
        )
        AND (
            SELECT COUNT(*) = COUNT(DISTINCT (key_value #>> '{}'))
            FROM JSONB_ARRAY_ELEMENTS(
                CASE WHEN JSONB_TYPEOF(keys) = 'array' THEN keys ELSE '[]'::JSONB END
            ) AS item(key_value)
        );
$$;
-- +migrate StatementEnd

-- +migrate StatementBegin
CREATE FUNCTION action_resource_bindings_valid(bindings JSONB, required_scope TEXT)
RETURNS BOOLEAN
LANGUAGE SQL IMMUTABLE
AS $$
    SELECT COALESCE(JSONB_TYPEOF(bindings) = 'array', FALSE)
        AND NOT EXISTS (
            SELECT 1
            FROM JSONB_ARRAY_ELEMENTS(
                CASE WHEN JSONB_TYPEOF(bindings) = 'array' THEN bindings ELSE '[]'::JSONB END
            ) AS item(binding)
            WHERE (
                JSONB_TYPEOF(binding) = 'object'
                AND JSONB_TYPEOF(binding -> 'resource_key') = 'string'
                AND binding ->> 'resource_key' ~ '^[a-z][a-z0-9_-]*(:[a-z][a-z0-9_-]*){2,}$'
                AND SPLIT_PART(binding ->> 'resource_key', ':', 1) = required_scope
                AND JSONB_TYPEOF(binding -> 'operation') = 'string'
                AND binding ->> 'operation' IN ('read', 'create', 'update', 'delete', '*')
                AND (
                    NOT (binding ? 'feature_keys')
                    OR JSONB_TYPEOF(binding -> 'feature_keys') = 'null'
                    OR action_scoped_keys_valid(
                        binding -> 'feature_keys',
                        required_scope,
                        '^[a-z][a-z0-9_-]*(:[a-z][a-z0-9_-]*){3,}$'
                    )
                )
                AND (
                    binding ->> 'operation' <> '*'
                    OR NOT (binding ? 'feature_keys')
                    OR JSONB_TYPEOF(binding -> 'feature_keys') = 'null'
                    OR JSONB_ARRAY_LENGTH(binding -> 'feature_keys') = 0
                )
            ) IS NOT TRUE
        )
        AND (
            SELECT COUNT(*) = COUNT(DISTINCT (binding ->> 'resource_key', binding ->> 'operation'))
            FROM JSONB_ARRAY_ELEMENTS(
                CASE WHEN JSONB_TYPEOF(bindings) = 'array' THEN bindings ELSE '[]'::JSONB END
            ) AS item(binding)
        );
$$;
-- +migrate StatementEnd

-- +migrate StatementBegin
CREATE FUNCTION action_default_config_valid(config JSONB, required_scope TEXT)
RETURNS BOOLEAN
LANGUAGE SQL IMMUTABLE
AS $$
    SELECT NOT (config ? 'bindings')
        AND config ? 'resource_keys'
        AND action_scoped_keys_valid(
            config -> 'resource_keys',
            required_scope,
            '^[a-z][a-z0-9_-]*(:[a-z][a-z0-9_-]*){2,}$'
        )
        AND (
            NOT (config ? 'feature_keys')
            OR JSONB_TYPEOF(config -> 'feature_keys') = 'null'
            OR action_scoped_keys_valid(
                config -> 'feature_keys',
                required_scope,
                '^[a-z][a-z0-9_-]*(:[a-z][a-z0-9_-]*){3,}$'
            )
        );
$$;
-- +migrate StatementEnd

CREATE TABLE t_action (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    action_group VARCHAR(128) NOT NULL,
    code VARCHAR(8) NOT NULL,
    word VARCHAR(128) NOT NULL,
    scope TEXT GENERATED ALWAYS AS (SPLIT_PART(word, ':', 1)) STORED NOT NULL,
    config JSONB NOT NULL,
    CONSTRAINT uk_action_code UNIQUE (code),
    CONSTRAINT uk_action_word UNIQUE (word),
    CONSTRAINT fk_action_scope FOREIGN KEY (scope) REFERENCES t_system_scope (scope_key) ON DELETE RESTRICT,
    CONSTRAINT ck_action_group CHECK (
        action_group ~ '^[a-z][a-z0-9_-]*(:[a-z][a-z0-9_-]*){2,}$'
        AND SPLIT_PART(action_group, ':', 1) = SPLIT_PART(word, ':', 1)
    ),
    CONSTRAINT ck_action_code CHECK (code ~ '^[A-Z0-9]{8}$'),
    CONSTRAINT ck_action_word_format CHECK (
        word ~ '^[a-z][a-z0-9_-]*(:[a-z][a-z0-9_-]*){3,}$'
    ),
    CONSTRAINT ck_action_config_shape CHECK (
        JSONB_TYPEOF(config) = 'object'
        AND NOT (config ? 'ui')
        AND NOT (config ? 'endpoints')
        AND (
            NOT (config ? 'permission_scope')
            OR (JSONB_TYPEOF(config -> 'permission_scope') = 'string' AND config ->> 'permission_scope' = '*')
        )
    ),
    CONSTRAINT ck_action_builtin CHECK (
        NOT (config ? 'builtin')
        OR (
            JSONB_TYPEOF(config -> 'builtin') = 'string'
            AND config ->> 'builtin' = 'default'
            AND config ->> 'builtin' = SPLIT_PART(word, ':', 2)
        )
    ),
    CONSTRAINT ck_action_resource_binding CHECK ((
        NOT (config ? 'resource_key') AND NOT (config ? 'operation')
        AND CASE
            WHEN config ->> 'builtin' = 'default' THEN action_default_config_valid(config, scope)
            ELSE NOT (config ? 'resource_keys')
                AND NOT (config ? 'feature_keys')
                AND action_resource_bindings_valid(config -> 'bindings', scope)
        END
    ) IS TRUE)
);

COMMENT ON TABLE t_action IS 'Scoped permission catalog with UI and transport mappings; labels reside in t_system_locale and topology in t_system_metadata';

COMMENT ON COLUMN t_action.created_at IS 'Row creation time in Unix milliseconds';

COMMENT ON COLUMN t_action.updated_at IS 'Last permission update time in Unix milliseconds';

COMMENT ON COLUMN t_action.action_group IS 'Stable scope:module:resource group identifier; label lookup uses frontend.groups[action_group]';

COMMENT ON COLUMN t_action.code IS 'Stable eight-character assignment code used by users, roles and user groups';

COMMENT ON COLUMN t_action.word IS 'Scope:operation:module:resource permission identifier; code is the stable assignment identity; label lookup uses frontend.actions[word]';

COMMENT ON COLUMN t_action.scope IS 'Stored scope derived from word referencing t_system_scope.scope_key; label lookup uses frontend.scopes[scope]';

COMMENT ON COLUMN t_action.config IS 'Explicit resource/operation bindings select logical feature keys; builtin=default selects explicit resources and features. UI and endpoint projections are resolved from t_system_metadata.resource_catalog on read';

CREATE INDEX idx_action_scope_group ON t_action (scope, action_group);

-- Built-in kinds are reserved catalog definitions, with at most one of each per scope.
CREATE UNIQUE INDEX uk_action_scope_builtin ON t_action (scope, (config ->> 'builtin'))
    WHERE config ? 'builtin';

CREATE TABLE t_role (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    name VARCHAR(50) NOT NULL,
    word VARCHAR(50) NOT NULL,
    CONSTRAINT uk_role_word UNIQUE (word),
    CONSTRAINT ck_role_name CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    CONSTRAINT ck_role_word CHECK (CHAR_LENGTH(TRIM(word)) > 0)
);

COMMENT ON TABLE t_role IS 'user roles';

COMMENT ON COLUMN t_role.created_at IS 'Row creation time in Unix milliseconds';

COMMENT ON COLUMN t_role.updated_at IS 'Last role update time in Unix milliseconds';

COMMENT ON COLUMN t_role.word IS 'unique role keyword used by clients';

CREATE TABLE t_user_group (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    name VARCHAR(50) NOT NULL,
    word VARCHAR(50) NOT NULL,
    CONSTRAINT uk_user_group_word UNIQUE (word),
    CONSTRAINT ck_user_group_name CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    CONSTRAINT ck_user_group_word CHECK (CHAR_LENGTH(TRIM(word)) > 0)
);

COMMENT ON TABLE t_user_group IS 'user permission groups';

COMMENT ON COLUMN t_user_group.created_at IS 'Row creation time in Unix milliseconds';

COMMENT ON COLUMN t_user_group.updated_at IS 'Last user group update time in Unix milliseconds';

COMMENT ON COLUMN t_user_group.word IS 'unique group keyword used by clients';

-- +migrate StatementBegin
CREATE FUNCTION user_metadata_keys_valid(payload JSONB)
RETURNS BOOLEAN
LANGUAGE SQL IMMUTABLE
AS $$
    WITH RECURSIVE nodes(val) AS (
        SELECT payload
        UNION ALL
        SELECT child.val
        FROM nodes
        CROSS JOIN LATERAL (
            SELECT elem.value AS val
            FROM JSONB_EACH(
                CASE WHEN JSONB_TYPEOF(nodes.val) = 'object' THEN nodes.val ELSE '{}'::JSONB END
            ) AS elem
            UNION ALL
            SELECT item.val
            FROM JSONB_ARRAY_ELEMENTS(
                CASE WHEN JSONB_TYPEOF(nodes.val) = 'array' THEN nodes.val ELSE '[]'::JSONB END
            ) AS item(val)
        ) AS child
    )
    SELECT NOT EXISTS (
        SELECT 1
        FROM nodes
        CROSS JOIN LATERAL JSONB_OBJECT_KEYS(
            CASE WHEN JSONB_TYPEOF(nodes.val) = 'object' THEN nodes.val ELSE '{}'::JSONB END
        ) AS k(key_name)
        WHERE k.key_name !~ '^[a-z][a-z0-9]*(_[a-z0-9]+)*$'
    );
$$;
-- +migrate StatementEnd

CREATE TABLE t_user (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    role_id BIGINT NULL,
    email_verified_at BIGINT NULL,
    last_logged_in_at BIGINT NULL,
    lock_expired_at BIGINT NULL,
    status SMALLINT NOT NULL DEFAULT 0,
    code VARCHAR(8) NOT NULL,
    username TEXT NOT NULL,
    email TEXT NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    CONSTRAINT uk_user_username UNIQUE (username),
    CONSTRAINT uk_user_email UNIQUE (email),
    CONSTRAINT uk_user_code UNIQUE (code),
    CONSTRAINT fk_user_role FOREIGN KEY (role_id) REFERENCES t_role (id) ON DELETE SET NULL,
    CONSTRAINT ck_user_username CHECK (username = LOWER(TRIM(username)) AND CHAR_LENGTH(username) BETWEEN 1 AND 256),
    CONSTRAINT ck_user_email CHECK (email IS NULL OR (email = LOWER(TRIM(email)) AND CHAR_LENGTH(email) BETWEEN 1 AND 254)),
    CONSTRAINT ck_user_email_verified CHECK (
        (email IS NULL AND email_verified_at IS NULL)
        OR (email IS NOT NULL AND email_verified_at IS NOT NULL AND email_verified_at > 0)
    ),
    CONSTRAINT ck_user_last_logged_in_at CHECK (last_logged_in_at IS NULL OR last_logged_in_at > 0),
    CONSTRAINT ck_user_code CHECK (code ~ '^[A-Z0-9]{8}$'),
    CONSTRAINT ck_user_status CHECK (status IN (0, 1, 2)),
    CONSTRAINT ck_user_lock_expired_at CHECK (
        (status = 2 AND lock_expired_at IS NOT NULL AND lock_expired_at >= 0)
        OR (status <> 2 AND lock_expired_at IS NULL)
    ),
    CONSTRAINT ck_user_metadata CHECK (
        JSONB_TYPEOF(metadata) = 'object'
        AND NOT (
            metadata ?| ARRAY[
                'lock_expired_at',
                'password_change_failures',
                'security_frozen_until',
                'password_reset_skipped',
                'totp_enrollment_skipped',
                'email_binding_skipped',
                'reject_register_reason'
            ]
        )
    )
);

COMMENT ON TABLE t_user IS 'Authentication users: identity, role assignment, account lifecycle and profile metadata';

COMMENT ON COLUMN t_user.created_at IS 'Account creation time in Unix milliseconds';

COMMENT ON COLUMN t_user.updated_at IS 'Last account update time in Unix milliseconds';

COMMENT ON COLUMN t_user.role_id IS 'optional role id';

COMMENT ON COLUMN t_user.email_verified_at IS 'Unix milliseconds when email possession was verified; non-null exactly when email is bound';

COMMENT ON COLUMN t_user.last_logged_in_at IS 'Last successful login time in Unix milliseconds; null before the first successful login';

COMMENT ON COLUMN t_user.lock_expired_at IS 'Lock expiry time in Unix milliseconds when status = 2 (0 means permanent lock); null otherwise';

COMMENT ON COLUMN t_user.status IS 'account state: 0 pending approval, 1 active, 2 locked';

COMMENT ON COLUMN t_user.code IS 'stable eight-character user code';

COMMENT ON COLUMN t_user.username IS 'Unique canonical lowercase login name';

COMMENT ON COLUMN t_user.email IS 'Verified canonical email login alias; NULL until binding is confirmed';

COMMENT ON COLUMN t_user.metadata IS 'User profile and preference attributes (language, timezone, ui_preferences, custom profile fields); never stores security state';

CREATE INDEX idx_user_role_id ON t_user (role_id) WHERE role_id IS NOT NULL;

CREATE INDEX idx_user_created_at ON t_user (created_at DESC, id DESC);

CREATE INDEX idx_user_last_logged_in_at ON t_user (last_logged_in_at DESC) WHERE last_logged_in_at IS NOT NULL;

CREATE INDEX idx_user_status ON t_user (status, id DESC);

-- +migrate StatementBegin
CREATE FUNCTION user_metadata_keys_check() RETURNS TRIGGER LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' AND NEW.metadata IS NOT DISTINCT FROM OLD.metadata THEN
        RETURN NEW;
    END IF;
    IF NEW.metadata IS NOT NULL AND NOT user_metadata_keys_valid(NEW.metadata) THEN
        RAISE check_violation USING CONSTRAINT = 'ck_user_metadata', MESSAGE = 'metadata keys must use snake_case';
    END IF;
    RETURN NEW;
END;
$$;
-- +migrate StatementEnd

CREATE TRIGGER user_metadata_keys_check BEFORE INSERT OR UPDATE OF metadata ON t_user
    FOR EACH ROW
    WHEN (NEW.metadata <> '{}'::jsonb)
    EXECUTE FUNCTION user_metadata_keys_check();

CREATE TABLE t_user_security (
    user_id BIGINT PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    frozen_until BIGINT NULL,
    credential_version INTEGER NOT NULL DEFAULT 1,
    login_count INTEGER NOT NULL DEFAULT 0,
    password_fail_count SMALLINT NOT NULL DEFAULT 0,
    password_change_fail_count SMALLINT NOT NULL DEFAULT 0,
    password_reset_by_admin BOOLEAN NOT NULL DEFAULT FALSE,
    totp_ever_bound BOOLEAN NOT NULL DEFAULT FALSE,
    totp_recovery_pending BOOLEAN NOT NULL DEFAULT FALSE,
    password_hash TEXT NOT NULL,
    metadata JSONB NULL,
    CONSTRAINT fk_user_security_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT ck_user_security_frozen_until CHECK (frozen_until IS NULL OR frozen_until > 0),
    CONSTRAINT ck_user_security_credential_version CHECK (credential_version > 0),
    CONSTRAINT ck_user_security_login_count CHECK (login_count >= 0),
    CONSTRAINT ck_user_security_password_fail_count CHECK (password_fail_count >= 0),
    CONSTRAINT ck_user_security_password_change_fail_count CHECK (password_change_fail_count >= 0),
    CONSTRAINT ck_user_security_password_reset_by_admin CHECK (NOT password_reset_by_admin OR login_count = 0),
    CONSTRAINT ck_user_security_password_hash CHECK (CHAR_LENGTH(password_hash) > 0),
    CONSTRAINT ck_user_security_metadata CHECK (
        metadata IS NULL
        OR (
            JSONB_TYPEOF(metadata) = 'object'
            AND metadata <> '{}'::jsonb
        )
    )
);

CREATE TRIGGER user_security_metadata_keys_check BEFORE INSERT OR UPDATE OF metadata ON t_user_security
    FOR EACH ROW
    WHEN (NEW.metadata IS NOT NULL)
    EXECUTE FUNCTION user_metadata_keys_check();

COMMENT ON TABLE t_user_security IS 'One-to-one authentication credentials, security counters and risk flags isolated from editable profile metadata';

COMMENT ON COLUMN t_user_security.user_id IS 'Owning user ID (primary key); created atomically with t_user and deleted on cascade';

COMMENT ON COLUMN t_user_security.created_at IS 'Security record creation time in Unix milliseconds';

COMMENT ON COLUMN t_user_security.updated_at IS 'Last security state update time in Unix milliseconds';

COMMENT ON COLUMN t_user_security.frozen_until IS 'Unix milliseconds until which email changes/unlinking are frozen after email recovery; NULL when not frozen';

COMMENT ON COLUMN t_user_security.credential_version IS 'Incremented atomically on credential changes to invalidate all previously issued sessions';

COMMENT ON COLUMN t_user_security.login_count IS 'Completed logins since account creation or the last administrator password reset; zero selects the configured onboarding password policy';

COMMENT ON COLUMN t_user_security.password_fail_count IS 'Consecutive login password verification failures';

COMMENT ON COLUMN t_user_security.password_change_fail_count IS 'Consecutive self-service password change failures; disables self-service changes at the configured threshold';

COMMENT ON COLUMN t_user_security.password_reset_by_admin IS 'Whether the outstanding password step follows an administrator reset and uses the administrator-reset policy';

COMMENT ON COLUMN t_user_security.totp_ever_bound IS 'Whether an authenticator was ever bound; once true, password-only email unlinking and optional enrollment skip remain disallowed';

COMMENT ON COLUMN t_user_security.totp_recovery_pending IS 'Whether authenticator recovery is awaiting replacement enrollment';

COMMENT ON COLUMN t_user_security.password_hash IS 'Adaptive password hash';

COMMENT ON COLUMN t_user_security.metadata IS 'Sparse security and onboarding flags not editable via profile updates (e.g. reject_register_reason, *_skipped); NULL when empty';

CREATE TABLE t_user_totp (
    user_id BIGINT PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    last_used_step BIGINT NOT NULL,
    period_seconds SMALLINT NOT NULL,
    secret_ciphertext TEXT NOT NULL,
    CONSTRAINT fk_user_totp_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT ck_user_totp_period CHECK (period_seconds > 0),
    CONSTRAINT ck_user_totp_step CHECK (last_used_step >= 0),
    CONSTRAINT ck_user_totp_secret CHECK (CHAR_LENGTH(secret_ciphertext) > 0)
);

COMMENT ON TABLE t_user_totp IS 'One confirmed authenticator per user; pending enrollment is stored separately in Redis';

COMMENT ON COLUMN t_user_totp.user_id IS 'Owning user ID (primary key); deleted on cascade when the user is deleted';

COMMENT ON COLUMN t_user_totp.created_at IS 'Authenticator binding time in Unix milliseconds; the row is created only after a valid TOTP';

COMMENT ON COLUMN t_user_totp.updated_at IS 'Last accepted authenticator verification time in Unix milliseconds';

COMMENT ON COLUMN t_user_totp.last_used_step IS 'Last accepted counter at the configured TOTP period; initialized by enrollment and updated under row lock to reject replay';

COMMENT ON COLUMN t_user_totp.period_seconds IS 'TOTP time step in whole seconds fixed at enrollment; independent of deployment defaults';

COMMENT ON COLUMN t_user_totp.secret_ciphertext IS 'AES-256-GCM encrypted TOTP secret, authenticated against its user ID; never return in user APIs';

CREATE TABLE t_user_recovery_code (
    user_id BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    code_hash BYTEA NOT NULL,
    CONSTRAINT pk_user_recovery_code PRIMARY KEY (user_id, code_hash),
    CONSTRAINT fk_user_recovery_code_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT ck_user_recovery_code_hash CHECK (OCTET_LENGTH(code_hash) = 32)
);

COMMENT ON TABLE t_user_recovery_code IS 'Immutable authenticator recovery codes; successful recovery deletes the entire set and the bound factor in one transaction';

COMMENT ON COLUMN t_user_recovery_code.created_at IS 'Recovery code issuance time in Unix milliseconds';

COMMENT ON COLUMN t_user_recovery_code.code_hash IS 'SHA-256 digest (32 bytes) of a cryptographically random 128-bit recovery code; plaintext shown only at enrollment';

CREATE TABLE t_user_user_group_relation (
    user_id BIGINT NOT NULL,
    user_group_id BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    CONSTRAINT pk_user_user_group_relation PRIMARY KEY (user_id, user_group_id),
    CONSTRAINT fk_user_user_group_relation_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT fk_user_user_group_relation_group FOREIGN KEY (user_group_id) REFERENCES t_user_group (id) ON DELETE CASCADE
);

COMMENT ON TABLE t_user_user_group_relation IS 'Immutable many-to-many relation between users and user groups; rows are inserted or deleted, never updated';

COMMENT ON COLUMN t_user_user_group_relation.created_at IS 'Membership creation time in Unix milliseconds';

COMMENT ON COLUMN t_user_user_group_relation.user_id IS 'related user id';

COMMENT ON COLUMN t_user_user_group_relation.user_group_id IS 'related user group id';

CREATE INDEX idx_user_group_member
    ON t_user_user_group_relation (user_group_id, user_id);

CREATE TABLE t_role_action_relation (
    role_id BIGINT NOT NULL,
    action_id BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    CONSTRAINT pk_role_action_relation PRIMARY KEY (role_id, action_id),
    CONSTRAINT fk_role_action_relation_role FOREIGN KEY (role_id) REFERENCES t_role (id) ON DELETE CASCADE,
    CONSTRAINT fk_role_action_relation_action FOREIGN KEY (action_id) REFERENCES t_action (id) ON DELETE CASCADE
);

COMMENT ON TABLE t_role_action_relation IS 'Immutable many-to-many relation between roles and actions; rows are inserted or deleted, never updated';

COMMENT ON COLUMN t_role_action_relation.role_id IS 'related role id';

COMMENT ON COLUMN t_role_action_relation.action_id IS 'related action id';

COMMENT ON COLUMN t_role_action_relation.created_at IS 'Assignment creation time in Unix milliseconds';

CREATE INDEX idx_role_action_action
    ON t_role_action_relation (action_id, role_id);

CREATE TABLE t_user_group_action_relation (
    user_group_id BIGINT NOT NULL,
    action_id BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    CONSTRAINT pk_user_group_action_relation PRIMARY KEY (user_group_id, action_id),
    CONSTRAINT fk_user_group_action_relation_group FOREIGN KEY (user_group_id) REFERENCES t_user_group (id) ON DELETE CASCADE,
    CONSTRAINT fk_user_group_action_relation_action FOREIGN KEY (action_id) REFERENCES t_action (id) ON DELETE CASCADE
);

COMMENT ON TABLE t_user_group_action_relation IS 'Immutable many-to-many relation between user groups and actions; rows are inserted or deleted, never updated';

COMMENT ON COLUMN t_user_group_action_relation.user_group_id IS 'related user group id';

COMMENT ON COLUMN t_user_group_action_relation.action_id IS 'related action id';

COMMENT ON COLUMN t_user_group_action_relation.created_at IS 'Assignment creation time in Unix milliseconds';

CREATE INDEX idx_user_group_action_action
    ON t_user_group_action_relation (action_id, user_group_id);

CREATE TABLE t_user_action_relation (
    user_id BIGINT NOT NULL,
    action_id BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    CONSTRAINT pk_user_action_relation PRIMARY KEY (user_id, action_id),
    CONSTRAINT fk_user_action_relation_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT fk_user_action_relation_action FOREIGN KEY (action_id) REFERENCES t_action (id) ON DELETE CASCADE
);

COMMENT ON TABLE t_user_action_relation IS 'Immutable many-to-many relation between users and direct actions; rows are inserted or deleted, never updated';

COMMENT ON COLUMN t_user_action_relation.user_id IS 'related user id';

COMMENT ON COLUMN t_user_action_relation.action_id IS 'related action id';

COMMENT ON COLUMN t_user_action_relation.created_at IS 'Assignment creation time in Unix milliseconds';

CREATE INDEX idx_user_action_action
    ON t_user_action_relation (action_id, user_id);

CREATE TABLE t_dictionary (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    revision INTEGER NOT NULL DEFAULT 1,
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    dictionary_key VARCHAR(100) NOT NULL,
    name VARCHAR(100) NOT NULL,
    value JSONB NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    CONSTRAINT uk_dictionary_key UNIQUE (dictionary_key),
    CONSTRAINT ck_dictionary_revision CHECK (revision > 0),
    CONSTRAINT ck_dictionary_key CHECK (dictionary_key ~ '^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$'),
    CONSTRAINT ck_dictionary_name CHECK (CHAR_LENGTH(TRIM(name)) > 0),
    CONSTRAINT ck_dictionary_description CHECK (CHAR_LENGTH(description) <= 2000)
);

COMMENT ON TABLE t_dictionary IS 'dynamic system constants and data dictionaries';

COMMENT ON COLUMN t_dictionary.created_at IS 'Row creation time in Unix milliseconds';

COMMENT ON COLUMN t_dictionary.updated_at IS 'Last dictionary update time in Unix milliseconds';

COMMENT ON COLUMN t_dictionary.revision IS 'Optimistic concurrency token incremented on every dictionary update';

COMMENT ON COLUMN t_dictionary.dictionary_key IS 'stable uppercase key with underscore-separated segments';

COMMENT ON COLUMN t_dictionary.value IS 'arbitrary JSON dictionary value';

COMMENT ON COLUMN t_dictionary.description IS 'administrator-facing purpose and usage notes';

COMMENT ON COLUMN t_dictionary.enabled IS 'whether runtime consumers may read this dictionary';

CREATE TABLE t_msg (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    sender_id BIGINT NULL,
    published_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    expired_at BIGINT NULL,
    withdrawn_at BIGINT NULL,
    type SMALLINT NOT NULL,
    scope SMALLINT NOT NULL,
    title VARCHAR(200) NOT NULL,
    content TEXT NOT NULL,
    request_key VARCHAR(128) NULL,
    payload_hash BYTEA NULL,
    CONSTRAINT fk_msg_sender FOREIGN KEY (sender_id) REFERENCES t_user (id) ON DELETE SET NULL,
    CONSTRAINT ck_msg_title CHECK (CHAR_LENGTH(TRIM(title)) > 0),
    CONSTRAINT ck_msg_content CHECK (CHAR_LENGTH(TRIM(content)) > 0 AND CHAR_LENGTH(content) <= 20000),
    CONSTRAINT ck_msg_type CHECK (type IN (1, 2)),
    CONSTRAINT ck_msg_scope CHECK (scope IN (1, 2)),
    CONSTRAINT ck_msg_expired_at CHECK (expired_at IS NULL OR expired_at > published_at),
    CONSTRAINT ck_msg_broadcast_expired_at CHECK (scope <> 1 OR expired_at IS NOT NULL),
    CONSTRAINT ck_msg_withdrawn_at CHECK (withdrawn_at IS NULL OR withdrawn_at > 0),
    CONSTRAINT ck_msg_idempotency CHECK (
        (request_key IS NULL AND payload_hash IS NULL)
        OR (
            request_key IS NOT NULL
            AND request_key COLLATE "C" ~ '^[A-Za-z0-9_.:-]+$'
            AND payload_hash IS NOT NULL
            AND OCTET_LENGTH(payload_hash) = 32
        )
    )
);

COMMENT ON TABLE t_msg IS 'In-app messages for broadcast and targeted delivery; withdrawals soft-mark withdrawn_at so idempotency retries cannot republish';

COMMENT ON COLUMN t_msg.created_at IS 'Message creation time in Unix milliseconds';

COMMENT ON COLUMN t_msg.updated_at IS 'Last message update time in Unix milliseconds';

COMMENT ON COLUMN t_msg.type IS 'Message category: 1 system, 2 notice';

COMMENT ON COLUMN t_msg.published_at IS 'Publication time in Unix milliseconds; a future value schedules visibility';

COMMENT ON COLUMN t_msg.expired_at IS 'Exclusive expiry time in Unix milliseconds; required for broadcast messages (scope = 1), null means a targeted message does not expire';

COMMENT ON COLUMN t_msg.withdrawn_at IS 'Soft-withdrawal time in Unix milliseconds; null means active, non-null hides the message from inbox and active listings';

COMMENT ON COLUMN t_msg.scope IS 'Message scope: 1 all (shared broadcast visible to users registered by publication), 2 targeted (recipients inserted at send time)';

COMMENT ON COLUMN t_msg.sender_id IS 'verified sender; null after sender account deletion';

COMMENT ON COLUMN t_msg.request_key IS 'Optional client-supplied X-Idempotent key scoped to sender_id for atomic send replay protection';

COMMENT ON COLUMN t_msg.payload_hash IS 'SHA-256 digest (32 bytes) of the normalized send request paired with request_key';

CREATE INDEX idx_msg_published_at ON t_msg (published_at DESC, id DESC) WHERE withdrawn_at IS NULL;

CREATE INDEX idx_msg_broadcast ON t_msg (published_at DESC, id DESC) INCLUDE (expired_at) WHERE scope = 1 AND withdrawn_at IS NULL;

CREATE INDEX idx_msg_broadcast_id ON t_msg (id) INCLUDE (published_at, expired_at) WHERE scope = 1 AND withdrawn_at IS NULL;

CREATE INDEX idx_msg_sender_id ON t_msg (sender_id) WHERE sender_id IS NOT NULL;

CREATE UNIQUE INDEX uk_msg_sender_request_key ON t_msg (sender_id, request_key) WHERE sender_id IS NOT NULL AND request_key IS NOT NULL;

CREATE INDEX idx_msg_expiry ON t_msg (expired_at, id) WHERE expired_at IS NOT NULL AND withdrawn_at IS NULL;

CREATE INDEX idx_msg_withdrawn ON t_msg (withdrawn_at, id) WHERE withdrawn_at IS NOT NULL;

CREATE TABLE t_msg_broadcast_state (
    id BIGINT PRIMARY KEY DEFAULT 1,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    version BIGINT NOT NULL DEFAULT 0,
    withdraw_version BIGINT NOT NULL DEFAULT 0,
    CONSTRAINT ck_msg_broadcast_state_singleton CHECK (id = 1),
    CONSTRAINT ck_msg_broadcast_state_version CHECK (version >= 0),
    CONSTRAINT ck_msg_broadcast_state_withdraw_version CHECK (withdraw_version >= 0)
);

COMMENT ON TABLE t_msg_broadcast_state IS 'Singleton version anchor incremented atomically on broadcast publication or withdrawal for O(1) lazy inbox status invalidation';

COMMENT ON COLUMN t_msg_broadcast_state.created_at IS 'Anchor creation time in Unix milliseconds';

COMMENT ON COLUMN t_msg_broadcast_state.updated_at IS 'Last broadcast version change time in Unix milliseconds';

COMMENT ON COLUMN t_msg_broadcast_state.version IS 'Monotonic broadcast mutation counter compared against t_user_msg_status.broadcast_version';

COMMENT ON COLUMN t_msg_broadcast_state.withdraw_version IS 'Monotonic broadcast withdrawal counter; advancing triggers full unread status recalculation';

CREATE TABLE t_msg_recipient (
    msg_id BIGINT NOT NULL,
    user_id BIGINT NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    read_at BIGINT NULL,
    deleted_at BIGINT NULL,
    CONSTRAINT pk_msg_recipient PRIMARY KEY (msg_id, user_id),
    CONSTRAINT fk_msg_recipient_message FOREIGN KEY (msg_id) REFERENCES t_msg (id) ON DELETE CASCADE,
    CONSTRAINT fk_msg_recipient_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE
);

COMMENT ON TABLE t_msg_recipient IS 'targeted delivery records and sparse per-user broadcast states; a missing broadcast state means unread';

COMMENT ON COLUMN t_msg_recipient.created_at IS 'Delivery or personal state creation time in Unix milliseconds';

COMMENT ON COLUMN t_msg_recipient.updated_at IS 'Last personal message state update time in Unix milliseconds';

COMMENT ON COLUMN t_msg_recipient.read_at IS 'Read time in Unix milliseconds; null means unread';

COMMENT ON COLUMN t_msg_recipient.deleted_at IS 'Personal deletion time in Unix milliseconds; null means not deleted; the tombstone prevents a deleted broadcast from reappearing';

CREATE INDEX idx_msg_recipient_user ON t_msg_recipient (user_id, msg_id);

CREATE INDEX idx_msg_recipient_unread ON t_msg_recipient (user_id, msg_id) WHERE read_at IS NULL AND deleted_at IS NULL;

CREATE TABLE t_user_msg_status (
    user_id BIGINT PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    broadcast_version BIGINT NOT NULL DEFAULT 0,
    withdraw_version BIGINT NOT NULL DEFAULT 0,
    last_broadcast_id BIGINT NOT NULL DEFAULT 0,
    latest_unread_at BIGINT NULL,
    next_refresh_at BIGINT NULL,
    unread_count INTEGER NOT NULL DEFAULT 0,
    CONSTRAINT fk_user_msg_status_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT ck_user_msg_status_broadcast_version CHECK (broadcast_version >= 0),
    CONSTRAINT ck_user_msg_status_withdraw_version CHECK (withdraw_version >= 0),
    CONSTRAINT ck_user_msg_status_last_broadcast_id CHECK (last_broadcast_id >= 0),
    CONSTRAINT ck_user_msg_status_count CHECK (unread_count >= 0),
    CONSTRAINT ck_user_msg_status_latest CHECK ((unread_count = 0) = (latest_unread_at IS NULL))
);

COMMENT ON TABLE t_user_msg_status IS 'Persisted inbox statistics; targeted writes update affected users in-transaction while broadcasts invalidate lazily via t_msg_broadcast_state';

COMMENT ON COLUMN t_user_msg_status.user_id IS 'Owning user ID (primary key); removed when the user is deleted';

COMMENT ON COLUMN t_user_msg_status.created_at IS 'Row creation time in Unix milliseconds';

COMMENT ON COLUMN t_user_msg_status.updated_at IS 'Last statistics update time in Unix milliseconds';

COMMENT ON COLUMN t_user_msg_status.broadcast_version IS 'Last observed t_msg_broadcast_state.version incorporated into this user statistics row';

COMMENT ON COLUMN t_user_msg_status.withdraw_version IS 'Last observed t_msg_broadcast_state.withdraw_version incorporated into this user statistics row';

COMMENT ON COLUMN t_user_msg_status.last_broadcast_id IS 'Highest broadcast t_msg.id incorporated into unread_count for incremental delta catch-up';

COMMENT ON COLUMN t_user_msg_status.latest_unread_at IS 'Latest publication Unix milliseconds among unread messages; null exactly when count is zero';

COMMENT ON COLUMN t_user_msg_status.next_refresh_at IS 'Next unread publication or expiry in Unix milliseconds; null means no scheduled refresh';

COMMENT ON COLUMN t_user_msg_status.unread_count IS 'Count of visible, unread, undeleted, unexpired, non-withdrawn messages';

CREATE INDEX idx_user_msg_status_refresh ON t_user_msg_status (next_refresh_at, user_id) WHERE next_refresh_at IS NOT NULL;

CREATE TABLE t_audit_event (
    id BIGSERIAL NOT NULL,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    user_id BIGINT NULL,
    step_up_verified_at BIGINT NULL,
    duration_ms INTEGER NOT NULL,
    kind SMALLINT NOT NULL,
    method SMALLINT NOT NULL DEFAULT 0,
    status SMALLINT NOT NULL,
    username VARCHAR(256) NOT NULL DEFAULT '',
    module VARCHAR(64) NOT NULL,
    path VARCHAR(1024) NOT NULL,
    ip INET NULL,
    user_agent VARCHAR(512) NOT NULL DEFAULT '',
    trace_id VARCHAR(128) NOT NULL DEFAULT '',
    error_code VARCHAR(128) NOT NULL DEFAULT '',
    operation VARCHAR(32) NOT NULL DEFAULT '',
    resource_type VARCHAR(64) NOT NULL DEFAULT '',
    resource_id VARCHAR(1024) NOT NULL DEFAULT '',
    step_up_fingerprint VARCHAR(128) NOT NULL DEFAULT '',
    delivery_id TEXT NULL,
    request_params JSONB NULL,
    response_params JSONB NULL,
    header JSONB NULL,
    CONSTRAINT pk_audit_event PRIMARY KEY (id, created_at),
    CONSTRAINT ck_audit_event_delivery_id CHECK (delivery_id IS NULL OR delivery_id <> ''),
    CONSTRAINT ck_audit_event_module CHECK (CHAR_LENGTH(TRIM(module)) > 0),
    CONSTRAINT ck_audit_event_path CHECK (CHAR_LENGTH(TRIM(path)) > 0),
    CONSTRAINT ck_audit_event_kind CHECK (kind IN (1, 2)),
    CONSTRAINT ck_audit_event_method CHECK (method BETWEEN 0 AND 9),
    CONSTRAINT ck_audit_event_user CHECK (user_id IS NULL OR user_id > 0),
    CONSTRAINT ck_audit_event_status CHECK (status BETWEEN 100 AND 599),
    CONSTRAINT ck_audit_event_duration CHECK (duration_ms >= 0),
    CONSTRAINT ck_audit_event_step_up CHECK (
        (step_up_verified_at IS NULL AND step_up_fingerprint = '')
        OR (step_up_verified_at IS NOT NULL AND step_up_verified_at > 0 AND CHAR_LENGTH(TRIM(step_up_fingerprint)) > 0)
    ),
    CONSTRAINT ck_audit_event_request_params CHECK (request_params IS NULL OR jsonb_typeof(request_params) <> 'null'),
    CONSTRAINT ck_audit_event_response_params CHECK (response_params IS NULL OR jsonb_typeof(response_params) <> 'null'),
    CONSTRAINT ck_audit_event_header CHECK (header IS NULL OR jsonb_typeof(header) = 'object')
) PARTITION BY RANGE (created_at);

CREATE TABLE t_audit_event_default PARTITION OF t_audit_event DEFAULT;

COMMENT ON TABLE t_audit_event IS 'Append-only login attempts and business HTTP mutations; only sanitized parameters, never raw secrets or file contents';

COMMENT ON COLUMN t_audit_event.id IS 'Independent row identifier';

COMMENT ON COLUMN t_audit_event.created_at IS 'Request start time in Unix milliseconds';

COMMENT ON COLUMN t_audit_event.user_id IS 'Verified actor ID, retained after user deletion; null for anonymous attempts';

COMMENT ON COLUMN t_audit_event.step_up_verified_at IS 'Unix milliseconds of the sensitive-operation verification, not login verification';

COMMENT ON COLUMN t_audit_event.duration_ms IS 'HTTP handler elapsed milliseconds, excluding audit persistence';

COMMENT ON COLUMN t_audit_event.kind IS 'Event kind: 1 login, 2 operation';

COMMENT ON COLUMN t_audit_event.method IS 'HTTP request method: 0 unknown/empty, 1 GET, 2 POST, 3 PUT, 4 PATCH, 5 DELETE, 6 HEAD, 7 OPTIONS, 8 CONNECT, 9 TRACE';

COMMENT ON COLUMN t_audit_event.status IS 'HTTP response status; 200 through 399 is classified as success';

COMMENT ON COLUMN t_audit_event.username IS 'Account snapshot; attempted account on failed login, not proof of verified identity';

COMMENT ON COLUMN t_audit_event.module IS 'Owning business capability';

COMMENT ON COLUMN t_audit_event.path IS 'Request path without query string';

COMMENT ON COLUMN t_audit_event.ip IS 'Client IPv4/IPv6 address from X-Verified-Client-IP, otherwise transport peer IP; NULL when absent or unparseable; source trust is enforced by deployment';

COMMENT ON COLUMN t_audit_event.user_agent IS 'Bounded client user-agent snapshot';

COMMENT ON COLUMN t_audit_event.trace_id IS 'Request trace correlation identifier, when tracing is enabled';

COMMENT ON COLUMN t_audit_event.error_code IS 'Stable public error code; empty for responses without a code';

COMMENT ON COLUMN t_audit_event.operation IS 'Business operation inferred from the registered audit target';

COMMENT ON COLUMN t_audit_event.resource_type IS 'Type of the business object being acted on';

COMMENT ON COLUMN t_audit_event.resource_id IS 'Target object identifier or comma-separated identifiers when available';

COMMENT ON COLUMN t_audit_event.step_up_fingerprint IS 'Opaque identifier of the sensitive-operation verification reused by this session; never derived from a secret or OTP';

COMMENT ON COLUMN t_audit_event.delivery_id IS 'Producer-generated Redis delivery identifier shared by events from one delivery, NULL for synchronous writes';

COMMENT ON COLUMN t_audit_event.request_params IS 'Sanitized query and body; secrets hidden, files represented by file, unsafe or oversized bodies omitted';

COMMENT ON COLUMN t_audit_event.response_params IS 'Sanitized response body; secrets hidden, files represented by file, unsafe or oversized bodies omitted';

COMMENT ON COLUMN t_audit_event.header IS 'Request headers for login and operation audit; sensitive values fully redacted';

CREATE UNIQUE INDEX uk_audit_event_delivery_kind ON t_audit_event (delivery_id, kind, created_at) WHERE delivery_id IS NOT NULL;

CREATE INDEX idx_audit_event_kind_time ON t_audit_event (kind, created_at DESC, id DESC);

CREATE INDEX idx_audit_event_username_time ON t_audit_event (username, kind, created_at DESC, id DESC) WHERE username <> '';

CREATE INDEX idx_audit_event_user_kind_time ON t_audit_event (user_id, kind, created_at DESC, id DESC) WHERE user_id IS NOT NULL;

CREATE TABLE t_auth_email_challenge (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    user_id BIGINT NULL,
    expired_at BIGINT NOT NULL,
    credential_version INTEGER NOT NULL,
    purpose SMALLINT NOT NULL,
    attempts SMALLINT NOT NULL DEFAULT 0,
    consumed BOOLEAN NOT NULL DEFAULT FALSE,
    unlink_confirmed BOOLEAN NOT NULL DEFAULT FALSE,
    browser_uuid UUID NOT NULL,
    verification_id TEXT NOT NULL,
    identifier TEXT NOT NULL,
    recipient TEXT NOT NULL DEFAULT '',
    code_hash BYTEA NOT NULL,
    CONSTRAINT uk_auth_email_challenge_verification_id UNIQUE (verification_id),
    CONSTRAINT fk_auth_email_challenge_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT ck_auth_email_challenge_purpose CHECK (purpose BETWEEN 1 AND 6),
    CONSTRAINT ck_auth_email_challenge_credential_version CHECK (credential_version >= 0),
    CONSTRAINT ck_auth_email_challenge_attempts CHECK (attempts >= 0),
    CONSTRAINT ck_auth_email_challenge_expired_at CHECK (expired_at > created_at),
    CONSTRAINT ck_auth_email_challenge_unlink_confirmed CHECK (NOT unlink_confirmed OR purpose = 5),
    CONSTRAINT ck_auth_email_challenge_verification_id CHECK (CHAR_LENGTH(TRIM(verification_id)) > 0),
    CONSTRAINT ck_auth_email_challenge_identifier CHECK (CHAR_LENGTH(TRIM(identifier)) > 0),
    CONSTRAINT ck_auth_email_challenge_target CHECK (
        (user_id IS NULL AND purpose = 1 AND recipient = '' AND credential_version = 0)
        OR (user_id IS NOT NULL AND recipient = LOWER(TRIM(recipient)) AND CHAR_LENGTH(recipient) BETWEEN 1 AND 254 AND credential_version > 0)
    ),
    CONSTRAINT ck_auth_email_challenge_hash CHECK (OCTET_LENGTH(code_hash) = 32)
);

COMMENT ON TABLE t_auth_email_challenge IS 'Interactive email verification challenges and unlink confirmation tickets';

COMMENT ON COLUMN t_auth_email_challenge.created_at IS 'Challenge creation time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_challenge.updated_at IS 'Last challenge state update time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_challenge.user_id IS 'Target user ID; NULL only for anti-enumeration decoy login challenges';

COMMENT ON COLUMN t_auth_email_challenge.expired_at IS 'Challenge expiry deadline in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_challenge.credential_version IS 'Account credential version snapshot when issued; zero for decoy login challenges';

COMMENT ON COLUMN t_auth_email_challenge.purpose IS 'Interactive challenge flow: 1 login, 2 bind, 3 email_change, 4 sensitive, 5 unlink, 6 totp_reset';

COMMENT ON COLUMN t_auth_email_challenge.attempts IS 'Failed verification attempt counter for this challenge';

COMMENT ON COLUMN t_auth_email_challenge.consumed IS 'Whether the challenge has been used, superseded or exhausted';

COMMENT ON COLUMN t_auth_email_challenge.unlink_confirmed IS 'Whether the user confirmed email unlinking through the confirmation link (purpose = 5 only)';

COMMENT ON COLUMN t_auth_email_challenge.browser_uuid IS 'Client browser binding UUID for interactive code and unlink flows';

COMMENT ON COLUMN t_auth_email_challenge.verification_id IS 'Opaque verification ticket shared with clients and linked outbox deliveries';

COMMENT ON COLUMN t_auth_email_challenge.identifier IS 'Flow-scoped binding key such as normalized login identifier, session ID or user key';

COMMENT ON COLUMN t_auth_email_challenge.recipient IS 'Canonical lowercase destination email; empty string only for decoy login challenges';

COMMENT ON COLUMN t_auth_email_challenge.code_hash IS 'HMAC-SHA-256 digest (32 bytes) of OTP or confirmation token';

CREATE INDEX idx_auth_email_challenge_browser ON t_auth_email_challenge (browser_uuid, purpose, created_at DESC, id DESC)
    WHERE NOT consumed;

CREATE INDEX idx_auth_email_challenge_expiry ON t_auth_email_challenge (expired_at, id);

CREATE INDEX idx_auth_email_challenge_user ON t_auth_email_challenge (user_id, consumed) WHERE user_id IS NOT NULL;

CREATE INDEX idx_auth_email_challenge_unlink_owner ON t_auth_email_challenge (user_id, created_at DESC, id DESC)
    WHERE purpose = 5 AND NOT consumed;

CREATE TABLE t_auth_email_outbox (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    user_id BIGINT NOT NULL,
    challenge_id BIGINT NULL,
    expired_at BIGINT NOT NULL,
    delivery_after BIGINT NULL,
    credential_version INTEGER NOT NULL,
    purpose SMALLINT NOT NULL,
    status SMALLINT NOT NULL DEFAULT 1,
    attempts SMALLINT NOT NULL DEFAULT 0,
    ticket_id TEXT NOT NULL,
    recipient TEXT NOT NULL,
    delivery_account TEXT NOT NULL DEFAULT '',
    delivery_language TEXT NOT NULL DEFAULT '',
    delivery_mac BYTEA NOT NULL,
    notice_detail JSONB NULL,
    CONSTRAINT uk_auth_email_outbox_ticket_id UNIQUE (ticket_id),
    CONSTRAINT ck_auth_email_outbox_user CHECK (user_id > 0),
    CONSTRAINT fk_auth_email_outbox_challenge FOREIGN KEY (challenge_id) REFERENCES t_auth_email_challenge (id) ON DELETE CASCADE,
    CONSTRAINT ck_auth_email_outbox_purpose CHECK (purpose BETWEEN 1 AND 14),
    CONSTRAINT ck_auth_email_outbox_challenge CHECK ((purpose BETWEEN 1 AND 6) = (challenge_id IS NOT NULL)),
    CONSTRAINT ck_auth_email_outbox_status CHECK (status IN (1, 2, 3)),
    CONSTRAINT ck_auth_email_outbox_credential_version CHECK (credential_version > 0),
    CONSTRAINT ck_auth_email_outbox_attempts CHECK (attempts >= 0),
    CONSTRAINT ck_auth_email_outbox_expired_at CHECK (expired_at > created_at),
    CONSTRAINT ck_auth_email_outbox_delivery_after CHECK (delivery_after IS NULL OR delivery_after > 0),
    CONSTRAINT ck_auth_email_outbox_ticket_id CHECK (CHAR_LENGTH(TRIM(ticket_id)) > 0),
    CONSTRAINT ck_auth_email_outbox_recipient CHECK (recipient = LOWER(TRIM(recipient)) AND CHAR_LENGTH(recipient) BETWEEN 1 AND 254),
    CONSTRAINT ck_auth_email_outbox_delivery_mac CHECK (OCTET_LENGTH(delivery_mac) = 32),
    CONSTRAINT ck_auth_email_outbox_notice_detail CHECK (
        notice_detail IS NULL
        OR (purpose >= 7 AND jsonb_typeof(notice_detail) = 'object')
    )
);

COMMENT ON TABLE t_auth_email_outbox IS 'Transactional email delivery outbox for interactive challenges and asynchronous security notices; jobs are enqueued via River InsertTx';

COMMENT ON COLUMN t_auth_email_outbox.created_at IS 'Outbox record creation time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_outbox.updated_at IS 'Last delivery state update time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_outbox.user_id IS 'Owning user ID; decoupled from t_user cascade deletion so background email delivery does not contend with user deletion';

COMMENT ON COLUMN t_auth_email_outbox.challenge_id IS 'Linked t_auth_email_challenge ID for interactive purposes 1-6; NULL for security notices 7-14';

COMMENT ON COLUMN t_auth_email_outbox.expired_at IS 'Delivery expiry deadline in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_outbox.delivery_after IS 'Next eligible delivery or active worker lease deadline in Unix milliseconds; NULL when immediately eligible';

COMMENT ON COLUMN t_auth_email_outbox.credential_version IS 'Account credential version snapshot when enqueued';

COMMENT ON COLUMN t_auth_email_outbox.purpose IS 'Flow and template selector: 1 login, 2 bind, 3 email_change, 4 sensitive, 5 unlink, 6 totp_reset, 7 unlink_notice, 8 totp_bound, 9 totp_rebound, 10 sensitive_notice, 11 email_linked, 12 email_change_recovery, 13 email_unlink_recovery, 14 email_recovered';

COMMENT ON COLUMN t_auth_email_outbox.status IS 'Delivery lifecycle state: 1 pending, 2 delivered, 3 cancelled';

COMMENT ON COLUMN t_auth_email_outbox.attempts IS 'Number of reserved SMTP delivery attempts';

COMMENT ON COLUMN t_auth_email_outbox.ticket_id IS 'Opaque delivery ticket shared with River job arguments; matches verification_id for challenge deliveries';

COMMENT ON COLUMN t_auth_email_outbox.recipient IS 'Canonical lowercase destination email address';

COMMENT ON COLUMN t_auth_email_outbox.delivery_account IS 'Account name snapshot captured at enqueue time for signed delivery rendering';

COMMENT ON COLUMN t_auth_email_outbox.delivery_language IS 'Preferred locale snapshot captured at enqueue time for signed delivery rendering';

COMMENT ON COLUMN t_auth_email_outbox.delivery_mac IS 'HMAC-SHA-256 digest (32 bytes) of immutable delivery inputs; workers reject modified rows';

COMMENT ON COLUMN t_auth_email_outbox.notice_detail IS 'Structured JSON rendering details for asynchronous notices (purpose >= 7); NULL when absent';

CREATE UNIQUE INDEX uk_auth_email_outbox_challenge ON t_auth_email_outbox (challenge_id)
    WHERE challenge_id IS NOT NULL;

CREATE INDEX idx_auth_email_outbox_user ON t_auth_email_outbox (user_id, status);

CREATE INDEX idx_auth_email_outbox_expiry ON t_auth_email_outbox (expired_at, id);

CREATE TABLE t_auth_email_cooldown (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    retry_at BIGINT NOT NULL,
    cooldown_key TEXT NOT NULL,
    CONSTRAINT uk_auth_email_cooldown_key UNIQUE (cooldown_key),
    CONSTRAINT ck_auth_email_cooldown_key CHECK (CHAR_LENGTH(TRIM(cooldown_key)) > 0),
    CONSTRAINT ck_auth_email_cooldown_retry_at CHECK (retry_at > 0)
);

COMMENT ON TABLE t_auth_email_cooldown IS 'Shared atomic send budgets for browser UUID, source IP and destination/account';

COMMENT ON COLUMN t_auth_email_cooldown.created_at IS 'Cooldown bucket creation time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_cooldown.updated_at IS 'Last cooldown update time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_cooldown.cooldown_key IS 'Browser, source IP or recipient send-budget key';

COMMENT ON COLUMN t_auth_email_cooldown.retry_at IS 'Earliest next allowed send time in Unix milliseconds';

CREATE INDEX idx_auth_email_cooldown_retry ON t_auth_email_cooldown (retry_at, id);

CREATE TABLE t_auth_email_recovery (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    user_id BIGINT NOT NULL,
    expired_at BIGINT NOT NULL,
    action SMALLINT NOT NULL,
    status SMALLINT NOT NULL DEFAULT 1,
    old_email TEXT NOT NULL,
    new_email TEXT NULL,
    token_hash BYTEA NOT NULL,
    CONSTRAINT fk_auth_email_recovery_user FOREIGN KEY (user_id) REFERENCES t_user (id) ON DELETE CASCADE,
    CONSTRAINT uk_auth_email_recovery_token_hash UNIQUE (token_hash),
    CONSTRAINT ck_auth_email_recovery_action CHECK (action IN (1, 2)),
    CONSTRAINT ck_auth_email_recovery_old_email CHECK (old_email = LOWER(TRIM(old_email)) AND CHAR_LENGTH(old_email) BETWEEN 1 AND 254),
    CONSTRAINT ck_auth_email_recovery_new_email CHECK (new_email IS NULL OR (new_email = LOWER(TRIM(new_email)) AND CHAR_LENGTH(new_email) BETWEEN 1 AND 254)),
    CONSTRAINT ck_auth_email_recovery_action_new_email CHECK ((action = 2 AND new_email IS NULL) OR (action = 1 AND new_email IS NOT NULL AND new_email <> old_email)),
    CONSTRAINT ck_auth_email_recovery_token_hash CHECK (OCTET_LENGTH(token_hash) = 32),
    CONSTRAINT ck_auth_email_recovery_status CHECK (status IN (1, 2, 3)),
    CONSTRAINT ck_auth_email_recovery_expired_at CHECK (expired_at > created_at)
);

COMMENT ON TABLE t_auth_email_recovery IS 'Linear email change and unlink recovery records; id orders upstream and downstream transitions per user';

COMMENT ON COLUMN t_auth_email_recovery.created_at IS 'Record creation time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_recovery.updated_at IS 'Last status update time in Unix milliseconds';

COMMENT ON COLUMN t_auth_email_recovery.action IS 'Originating mutation: 1 change, 2 unbind';

COMMENT ON COLUMN t_auth_email_recovery.old_email IS 'Displaced verified email reserved against other accounts while active and unexpired';

COMMENT ON COLUMN t_auth_email_recovery.new_email IS 'Replacement email for change actions; NULL for unbind';

COMMENT ON COLUMN t_auth_email_recovery.token_hash IS 'SHA-256 digest (32 bytes) of the opaque recovery token';

COMMENT ON COLUMN t_auth_email_recovery.status IS 'Lifecycle state: 1 active, 2 reverted, 3 invalidated';

COMMENT ON COLUMN t_auth_email_recovery.expired_at IS 'Recovery deadline in Unix milliseconds';

CREATE INDEX idx_auth_email_recovery_active_old_email
    ON t_auth_email_recovery (old_email, expired_at)
    WHERE status = 1;

CREATE INDEX idx_auth_email_recovery_user_status
    ON t_auth_email_recovery (user_id, status, id);

CREATE INDEX idx_auth_email_recovery_expiry
    ON t_auth_email_recovery (expired_at, id);

-- +migrate StatementBegin
CREATE FUNCTION auth_email_alias_check() RETURNS TRIGGER LANGUAGE plpgsql AS $$
DECLARE
    now_ms BIGINT;
    lock_key BIGINT;
    normalized_username TEXT;
    normalized_email TEXT;
    username_changed BOOLEAN;
    email_changed BOOLEAN;
    check_username BOOLEAN;
    check_email BOOLEAN;
BEGIN
    username_changed := TG_OP = 'INSERT' OR (NEW.username IS DISTINCT FROM OLD.username);
    email_changed := TG_OP = 'INSERT' OR (NEW.email IS DISTINCT FROM OLD.email);
    IF NOT username_changed AND NOT email_changed THEN
        RETURN NULL;
    END IF;
    normalized_username := LOWER(TRIM(NEW.username));
    normalized_email := CASE WHEN NEW.email IS NOT NULL THEN LOWER(TRIM(NEW.email)) END;
    check_username := username_changed;
    check_email := email_changed AND normalized_email IS NOT NULL;
    FOR lock_key IN
        SELECT DISTINCT hashtextextended(TG_TABLE_SCHEMA || ':' || alias, 713642869) AS k
        FROM UNNEST(ARRAY[
            CASE WHEN check_username THEN normalized_username END,
            CASE WHEN check_email THEN normalized_email END,
            CASE WHEN TG_OP = 'UPDATE' AND email_changed AND OLD.email IS NOT NULL THEN LOWER(TRIM(OLD.email)) END
        ]) AS alias
        WHERE alias IS NOT NULL AND alias <> ''
        ORDER BY k
    LOOP
        PERFORM pg_advisory_xact_lock(lock_key);
    END LOOP;
    IF NOT check_username AND NOT check_email THEN
        RETURN NULL;
    END IF;
    now_ms := FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint;
    IF (check_username AND (
        EXISTS (SELECT 1 FROM t_user u WHERE u.id <> NEW.id AND u.email = normalized_username)
        OR EXISTS (
            SELECT 1 FROM t_auth_email_recovery r WHERE r.user_id <> NEW.id
                AND r.status = 1
                AND r.expired_at > now_ms
                AND r.old_email = normalized_username
        )
    )) OR (check_email AND (
        EXISTS (SELECT 1 FROM t_user u WHERE u.id <> NEW.id AND u.username = normalized_email)
        OR EXISTS (
            SELECT 1 FROM t_auth_email_recovery r WHERE r.user_id <> NEW.id
                AND r.status = 1
                AND r.expired_at > now_ms
                AND r.old_email = normalized_email
        )
    )) THEN
        RAISE unique_violation USING CONSTRAINT = 'uk_user_login_alias', MESSAGE = 'login alias is already in use';
    END IF;
    RETURN NULL;
END;
$$;
-- +migrate StatementEnd

CREATE TRIGGER auth_email_alias_check AFTER INSERT OR UPDATE OF username, email ON t_user
    FOR EACH ROW EXECUTE FUNCTION auth_email_alias_check();

CREATE TABLE t_sensitive_scan (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    slot BIGINT NOT NULL,
    completed BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT uk_sensitive_scan_slot UNIQUE (slot)
);

COMMENT ON TABLE t_sensitive_scan IS 'Append-only deduplicated ten-minute scan batches claiming pending sensitive operations';

COMMENT ON COLUMN t_sensitive_scan.created_at IS 'Scan batch reservation time in Unix milliseconds';

COMMENT ON COLUMN t_sensitive_scan.slot IS 'Monotonic ten-minute UTC epoch bucket index used for idempotent scan reservation';

COMMENT ON COLUMN t_sensitive_scan.completed IS 'Whether all pending operations for this slot have been claimed; incomplete slots can be resumed on retry';

CREATE INDEX idx_sensitive_scan_created ON t_sensitive_scan (created_at, id);

CREATE TABLE t_sensitive_operation (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    user_id BIGINT NOT NULL,
    scan_id BIGINT NULL,
    operation_kind SMALLINT NOT NULL DEFAULT 4,
    permission_related BOOLEAN NOT NULL DEFAULT FALSE,
    CONSTRAINT ck_sensitive_operation_user CHECK (user_id > 0),
    CONSTRAINT fk_sensitive_operation_scan FOREIGN KEY (scan_id) REFERENCES t_sensitive_scan (id) ON DELETE RESTRICT,
    CONSTRAINT ck_sensitive_operation_kind CHECK (operation_kind IN (1, 2, 3, 4))
);

COMMENT ON TABLE t_sensitive_operation IS 'Committed high-risk user mutations queued for periodic security alert aggregation';

COMMENT ON COLUMN t_sensitive_operation.created_at IS 'Operation commit time in Unix milliseconds';

COMMENT ON COLUMN t_sensitive_operation.updated_at IS 'Last scan claim update time in Unix milliseconds';

COMMENT ON COLUMN t_sensitive_operation.user_id IS 'Acting user ID whose mutation is evaluated for alert tiers; decoupled from t_user cascade deletion so background scans do not contend with user deletion';

COMMENT ON COLUMN t_sensitive_operation.scan_id IS 'Scan which evaluated this committed mutation; NULL until claimed';

COMMENT ON COLUMN t_sensitive_operation.operation_kind IS 'Committed business operation category: 1 create, 2 update, 3 delete, 4 other; action endpoints such as publication and credential binding count as update';

COMMENT ON COLUMN t_sensitive_operation.permission_related IS 'Overlapping permission-related classification, including grant fields and permission catalog mutations';

CREATE INDEX idx_sensitive_operation_actor ON t_sensitive_operation (user_id, created_at, id);

CREATE INDEX idx_sensitive_operation_pending ON t_sensitive_operation (created_at, id) WHERE scan_id IS NULL;

CREATE INDEX idx_sensitive_operation_scan ON t_sensitive_operation (scan_id) WHERE scan_id IS NOT NULL;

CREATE INDEX idx_sensitive_operation_claimed_created ON t_sensitive_operation (created_at, id) WHERE scan_id IS NOT NULL;

-- +migrate StatementBegin
CREATE FUNCTION mail_template_content_valid(content JSONB, require_publishable BOOLEAN DEFAULT FALSE)
RETURNS BOOLEAN
LANGUAGE SQL IMMUTABLE
AS $$
    SELECT COALESCE(JSONB_TYPEOF(content) = 'object', FALSE)
        AND EXISTS (
            SELECT 1
            FROM JSONB_EACH(
                CASE WHEN JSONB_TYPEOF(content) = 'object' THEN content ELSE '{}'::JSONB END
            )
        )
        AND NOT EXISTS (
            SELECT 1
            FROM JSONB_EACH(
                CASE WHEN JSONB_TYPEOF(content) = 'object' THEN content ELSE '{}'::JSONB END
            ) AS item(locale, translation)
            WHERE (
                locale ~ '^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$'
                AND CHAR_LENGTH(locale) <= 32
                AND JSONB_TYPEOF(translation) = 'object'
                AND JSONB_TYPEOF(translation -> 'subject') = 'string'
                AND (translation ->> 'subject') !~ E'[\r\n]'
                AND JSONB_TYPEOF(translation -> 'html') = 'string'
                AND JSONB_TYPEOF(translation -> 'text') = 'string'
                AND (
                    NOT COALESCE(require_publishable, FALSE)
                    OR (
                        CHAR_LENGTH(TRIM(translation ->> 'subject')) > 0
                        AND CHAR_LENGTH(TRIM(translation ->> 'html')) > 0
                    )
                )
                AND (
                    NOT (translation ? 'preview_values')
                    OR JSONB_TYPEOF(translation -> 'preview_values') = 'null'
                    OR (
                        JSONB_TYPEOF(translation -> 'preview_values') = 'object'
                        AND NOT EXISTS (
                            SELECT 1
                            FROM JSONB_EACH(
                                CASE
                                    WHEN JSONB_TYPEOF(translation -> 'preview_values') = 'object'
                                    THEN translation -> 'preview_values'
                                    ELSE '{}'::JSONB
                                END
                            ) AS preview(key, val)
                            WHERE preview.key !~ '^[A-Za-z_][A-Za-z0-9_]*$'
                                OR CHAR_LENGTH(preview.key) > 100
                                OR JSONB_TYPEOF(val) <> 'string'
                        )
                    )
                )
            ) IS NOT TRUE
        );
$$;
-- +migrate StatementEnd

-- +migrate StatementBegin
CREATE FUNCTION mail_template_names_valid(names JSONB, require_publishable BOOLEAN DEFAULT FALSE)
RETURNS BOOLEAN
LANGUAGE SQL IMMUTABLE
AS $$
    SELECT COALESCE(JSONB_TYPEOF(names) = 'object', FALSE)
        AND EXISTS (
            SELECT 1
            FROM JSONB_EACH(
                CASE WHEN JSONB_TYPEOF(names) = 'object' THEN names ELSE '{}'::JSONB END
            ) AS item(locale, val)
            WHERE JSONB_TYPEOF(val) = 'string'
                AND CHAR_LENGTH(TRIM(val #>> '{}')) > 0
        )
        AND NOT EXISTS (
            SELECT 1
            FROM JSONB_EACH(
                CASE WHEN JSONB_TYPEOF(names) = 'object' THEN names ELSE '{}'::JSONB END
            ) AS item(locale, val)
            WHERE (
                locale ~ '^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8})*$'
                AND CHAR_LENGTH(locale) <= 32
                AND JSONB_TYPEOF(val) = 'string'
                AND CHAR_LENGTH(val #>> '{}') <= 100
                AND (val #>> '{}') !~ E'[\r\n]'
                AND (NOT COALESCE(require_publishable, FALSE) OR CHAR_LENGTH(TRIM(val #>> '{}')) > 0)
            ) IS NOT TRUE
        );
$$;
-- +migrate StatementEnd

CREATE TABLE t_mail_template (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    updated_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    revision INTEGER NOT NULL DEFAULT 1,
    published_version INTEGER NULL,
    category SMALLINT NOT NULL,
    template_id TEXT NOT NULL,
    names JSONB NOT NULL,
    draft_content JSONB NULL,
    CONSTRAINT uk_mail_template_template_id UNIQUE (template_id),
    CONSTRAINT ck_mail_template_id CHECK (template_id ~ '^[a-z][a-z0-9_.-]{0,99}$'),
    CONSTRAINT ck_mail_template_names CHECK (mail_template_names_valid(names, FALSE) IS TRUE),
    CONSTRAINT ck_mail_template_category CHECK (category IN (1, 2, 3, 4, 5)),
    CONSTRAINT ck_mail_template_revision CHECK (revision > 0 AND (published_version IS NULL OR published_version > 0)),
    CONSTRAINT ck_mail_template_draft_content CHECK ((
        (draft_content IS NULL AND published_version IS NOT NULL)
        OR (draft_content IS NOT NULL AND mail_template_content_valid(draft_content, FALSE))
    ) IS TRUE)
);

COMMENT ON TABLE t_mail_template IS 'Editable email templates with optimistic concurrency and sparse draft storage; runtime delivery uses published versions';

COMMENT ON COLUMN t_mail_template.created_at IS 'Template creation time in Unix milliseconds';

COMMENT ON COLUMN t_mail_template.updated_at IS 'Last draft or publication update time in Unix milliseconds';

COMMENT ON COLUMN t_mail_template.revision IS 'Optimistic concurrency token incremented by every draft or publication change';

COMMENT ON COLUMN t_mail_template.published_version IS 'Latest published version number; NULL when no version has been published yet';

COMMENT ON COLUMN t_mail_template.category IS 'Template classification: 1 verification, 2 confirmation, 3 security, 4 notification, 5 recovery';

COMMENT ON COLUMN t_mail_template.template_id IS 'Editable unique business identifier; numeric primary key and publication history remain stable';

COMMENT ON COLUMN t_mail_template.names IS 'Localized template names keyed by locale tag';

COMMENT ON COLUMN t_mail_template.draft_content IS 'Editable per-language draft subject, HTML, text and preview-only examples; NULL when no draft differs from published_version';

CREATE TABLE t_mail_template_version (
    id BIGSERIAL PRIMARY KEY,
    created_at BIGINT NOT NULL DEFAULT (FLOOR(EXTRACT(EPOCH FROM statement_timestamp()) * 1000)::bigint),
    template_pk BIGINT NOT NULL,
    published_by BIGINT NULL,
    version INTEGER NOT NULL,
    category SMALLINT NOT NULL,
    names JSONB NOT NULL,
    content JSONB NOT NULL,
    CONSTRAINT fk_mail_template_version_template FOREIGN KEY (template_pk) REFERENCES t_mail_template (id) ON DELETE CASCADE,
    CONSTRAINT fk_mail_template_version_published_by FOREIGN KEY (published_by) REFERENCES t_user (id) ON DELETE SET NULL,
    CONSTRAINT uk_mail_template_version UNIQUE (template_pk, version),
    CONSTRAINT ck_mail_template_version CHECK (version > 0),
    CONSTRAINT ck_mail_template_version_names CHECK (mail_template_names_valid(names, TRUE) IS TRUE),
    CONSTRAINT ck_mail_template_version_category CHECK (category IN (1, 2, 3, 4, 5)),
    CONSTRAINT ck_mail_template_version_content CHECK (mail_template_content_valid(content, TRUE) IS TRUE)
);

COMMENT ON TABLE t_mail_template_version IS 'Immutable published snapshots of email templates used for delivery and rollback';

COMMENT ON COLUMN t_mail_template_version.created_at IS 'Version publication time in Unix milliseconds';

COMMENT ON COLUMN t_mail_template_version.template_pk IS 'Stable parent t_mail_template primary key';

COMMENT ON COLUMN t_mail_template_version.version IS 'Monotonic published version number starting at 1 per template';

COMMENT ON COLUMN t_mail_template_version.category IS 'Published template category snapshot: 1 verification, 2 confirmation, 3 security, 4 notification, 5 recovery';

COMMENT ON COLUMN t_mail_template_version.names IS 'Published localized template names snapshot keyed by locale tag';

COMMENT ON COLUMN t_mail_template_version.content IS 'Immutable publication snapshot; restoring it creates a new draft';

COMMENT ON COLUMN t_mail_template_version.published_by IS 'Publisher user ID; NULL for seed data or after publisher account deletion';

CREATE INDEX idx_mail_template_version_published_by ON t_mail_template_version (published_by) WHERE published_by IS NOT NULL;

ALTER TABLE t_mail_template
    ADD CONSTRAINT fk_mail_template_published_version
    FOREIGN KEY (id, published_version)
    REFERENCES t_mail_template_version (template_pk, version)
    DEFERRABLE INITIALLY DEFERRED;

-- +migrate Down
ALTER TABLE t_mail_template DROP CONSTRAINT fk_mail_template_published_version;

DROP TABLE t_mail_template_version;

DROP TABLE t_mail_template;

DROP FUNCTION mail_template_names_valid(JSONB, BOOLEAN);

DROP FUNCTION mail_template_content_valid(JSONB, BOOLEAN);

DROP TABLE t_sensitive_operation;

DROP TABLE t_sensitive_scan;

DROP TABLE t_auth_email_cooldown;

DROP TABLE t_auth_email_outbox;

DROP TABLE t_auth_email_challenge;

DROP TRIGGER auth_email_alias_check ON t_user;

DROP FUNCTION auth_email_alias_check();

DROP TABLE t_auth_email_recovery;

DROP TABLE t_audit_event;

DROP TABLE t_user_msg_status;

DROP TABLE t_msg_recipient;

DROP TABLE t_msg_broadcast_state;

DROP TABLE t_msg;

DROP TABLE t_dictionary;

DROP TABLE t_user_action_relation;

DROP TABLE t_user_group_action_relation;

DROP TABLE t_role_action_relation;

DROP TABLE t_user_user_group_relation;

DROP TABLE t_user_recovery_code;

DROP TABLE t_user_totp;

DROP TRIGGER user_security_metadata_keys_check ON t_user_security;

DROP TABLE t_user_security;

DROP TRIGGER user_metadata_keys_check ON t_user;

DROP FUNCTION user_metadata_keys_check();

DROP TABLE t_user;

DROP FUNCTION user_metadata_keys_valid(JSONB);

DROP TABLE t_user_group;

DROP TABLE t_role;

DROP TABLE t_action;

DROP FUNCTION action_default_config_valid(JSONB, TEXT);

DROP FUNCTION action_resource_bindings_valid(JSONB, TEXT);

DROP FUNCTION action_scoped_keys_valid(JSONB, TEXT, TEXT);

DROP TABLE t_system_metadata;

DROP TABLE t_system_scope;

DROP TABLE t_system_locale;
