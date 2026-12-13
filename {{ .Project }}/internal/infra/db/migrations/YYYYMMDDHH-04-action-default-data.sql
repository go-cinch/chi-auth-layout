-- +migrate Up
-- Final action definitions. Codes remain stable assignment identities; words and
-- multilingual action keys identify each scope:operation:module:resource.
-- Binding-backed actions resolve their UI and endpoints from the current resource catalog on read.
INSERT INTO t_action (action_group, code, word, config) VALUES
    ('admin:system:high-risk', 'M6TG8SR9', 'admin:all:system:all', $json${
    "bindings": [
        {
            "operation": "*",
            "feature_keys": [],
            "resource_key": "admin:high-risk:all"
        }
    ],
    "permission_scope": "*"
}$json$::JSONB),
    ('admin:system:default', 'B7RP4HYW', 'admin:default:system:default', $json${
    "builtin": "default",
    "feature_keys": [
        "admin:account:profile:default-access",
        "admin:msg:inbox:default-access",
        "admin:default:session:access"
    ],
    "resource_keys": [
        "admin:account:profile",
        "admin:msg:inbox",
        "admin:default:session",
        "admin:dashboard:overview"
    ]
}$json$::JSONB),
    ('admin:dashboard:overview', '35VY9TRL', 'admin:read:dashboard:overview', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "admin:dashboard:overview"
        }
    ]
}$json$::JSONB),
    ('admin:system:user', 'Y6RW5544', 'admin:read:system:user', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:user:query",
                "admin:system:user:reset-query",
                "admin:system:user:refresh",
                "admin:system:user:view-detail"
            ],
            "resource_key": "admin:system:user"
        }
    ]
}$json$::JSONB),
    ('admin:system:user', 'PMWSQYY5', 'admin:create:system:user', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user:create"
            ],
            "resource_key": "admin:system:user"
        }
    ]
}$json$::JSONB),
    ('admin:system:user', 'R2LTBEEG', 'admin:update:system:user', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user:edit",
                "admin:system:user:approve",
                "admin:system:user:lock",
                "admin:system:user:unlock",
                "admin:system:user:reset-totp",
                "admin:system:user:reset-password"
            ],
            "resource_key": "admin:system:user"
        }
    ]
}$json$::JSONB),
    ('admin:system:user', 'JBVF9YWV', 'admin:delete:system:user', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user:delete",
                "admin:system:user:delete-selected"
            ],
            "resource_key": "admin:system:user"
        }
    ]
}$json$::JSONB),
    ('admin:system:user-group', 'F9PEAFVW', 'admin:read:system:user-group', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:user-group:query",
                "admin:system:user-group:reset-query",
                "admin:system:user-group:refresh",
                "admin:system:user-group:view-detail",
                "admin:system:user-group:view-members"
            ],
            "resource_key": "admin:system:user-group"
        }
    ]
}$json$::JSONB),
    ('admin:system:user-group', 'VLN9HX2E', 'admin:create:system:user-group', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user-group:create"
            ],
            "resource_key": "admin:system:user-group"
        }
    ]
}$json$::JSONB),
    ('admin:system:user-group', 'K4AQMSC6', 'admin:update:system:user-group', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user-group:edit",
                "admin:system:user-group:add-members",
                "admin:system:user-group:remove-members"
            ],
            "resource_key": "admin:system:user-group"
        }
    ]
}$json$::JSONB),
    ('admin:system:user-group', 'B2VYAELW', 'admin:delete:system:user-group', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user-group:delete",
                "admin:system:user-group:delete-selected"
            ],
            "resource_key": "admin:system:user-group"
        }
    ]
}$json$::JSONB),
    ('admin:system:role', 'XXY567KR', 'admin:read:system:role', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:role:query",
                "admin:system:role:reset-query",
                "admin:system:role:refresh",
                "admin:system:role:view-detail"
            ],
            "resource_key": "admin:system:role"
        }
    ]
}$json$::JSONB),
    ('admin:system:role', '3V5GWBQT', 'admin:create:system:role', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:role:create"
            ],
            "resource_key": "admin:system:role"
        }
    ]
}$json$::JSONB),
    ('admin:system:role', 'QYALLJEG', 'admin:update:system:role', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:role:edit"
            ],
            "resource_key": "admin:system:role"
        }
    ]
}$json$::JSONB),
    ('admin:system:role', 'K5VF772F', 'admin:delete:system:role', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:role:delete",
                "admin:system:role:delete-selected"
            ],
            "resource_key": "admin:system:role"
        }
    ]
}$json$::JSONB),
    ('admin:system:action', 'E66VGBKA', 'admin:read:system:action', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:action:query",
                "admin:system:action:reset-query",
                "admin:system:action:refresh",
                "admin:system:action:view-detail"
            ],
            "resource_key": "admin:system:action"
        }
    ]
}$json$::JSONB),
    ('admin:system:action', '5RNWYB4S', 'admin:create:system:action', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:action:create",
                "admin:system:action:create-group"
            ],
            "resource_key": "admin:system:action"
        }
    ]
}$json$::JSONB),
    ('admin:system:action', 'TW535HD8', 'admin:update:system:action', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:action:edit",
                "admin:system:action:reorder-groups",
                "admin:system:action:edit-group"
            ],
            "resource_key": "admin:system:action"
        }
    ]
}$json$::JSONB),
    ('admin:system:action', 'V75R23SD', 'admin:delete:system:action', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:action:delete",
                "admin:system:action:delete-selected",
                "admin:system:action:delete-group"
            ],
            "resource_key": "admin:system:action"
        }
    ]
}$json$::JSONB),
    ('admin:system:dictionary', 'H3HW2LEB', 'admin:read:system:dictionary', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:dictionary:query",
                "admin:system:dictionary:reset-query",
                "admin:system:dictionary:refresh",
                "admin:system:dictionary:view-detail"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('admin:system:dictionary', 'HED6QQTL', 'admin:create:system:dictionary', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:dictionary:create"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('admin:system:dictionary', 'E3WB6LE7', 'admin:update:system:dictionary', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:dictionary:edit"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('admin:system:dictionary', 'MCHJ3RY3', 'admin:delete:system:dictionary', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:dictionary:delete",
                "admin:system:dictionary:delete-selected"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('admin:system:msg', 'JJNWC246', 'admin:read:system:msg', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:msg:query",
                "admin:system:msg:reset-query",
                "admin:system:msg:refresh",
                "admin:system:msg:view-detail"
            ],
            "resource_key": "admin:system:msg"
        }
    ]
}$json$::JSONB),
    ('admin:system:msg', '9TS8JETG', 'admin:create:system:msg', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:msg:send"
            ],
            "resource_key": "admin:system:msg"
        }
    ]
}$json$::JSONB),
    ('admin:system:msg', 'SNP225K5', 'admin:delete:system:msg', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:msg:delete",
                "admin:system:msg:delete-selected"
            ],
            "resource_key": "admin:system:msg"
        }
    ]
}$json$::JSONB),
    ('admin:audit:login', '47WDGP7H', 'admin:read:audit:login', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:audit:login:query",
                "admin:audit:login:reset-query",
                "admin:audit:login:refresh",
                "admin:audit:login:view-detail",
                "admin:audit:login:export-report"
            ],
            "resource_key": "admin:audit:login"
        }
    ]
}$json$::JSONB),
    ('admin:audit:operation', 'GW3JY8SJ', 'admin:read:audit:operation', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:audit:operation:query",
                "admin:audit:operation:reset-query",
                "admin:audit:operation:refresh",
                "admin:audit:operation:view-detail",
                "admin:audit:operation:export-report"
            ],
            "resource_key": "admin:audit:operation"
        }
    ]
}$json$::JSONB),
    ('admin:dashboard:workspace', 'SKFRSH2E', 'admin:read:dashboard:workspace', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "admin:dashboard:workspace"
        }
    ]
}$json$::JSONB),
    ('admin:system:high-risk', 'HFSNA574', 'admin:grant:system:permission-admin', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:role:query",
                "admin:system:role:reset-query",
                "admin:system:role:refresh",
                "admin:system:role:view-detail"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:role:create"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:role:edit"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:role:delete",
                "admin:system:role:delete-selected"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:action:query",
                "admin:system:action:reset-query",
                "admin:system:action:refresh",
                "admin:system:action:view-detail"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:action:create",
                "admin:system:action:create-group"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:action:edit",
                "admin:system:action:edit-group",
                "admin:system:action:reorder-groups"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:action:delete",
                "admin:system:action:delete-selected",
                "admin:system:action:delete-group"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:user:query",
                "admin:system:user:reset-query",
                "admin:system:user:refresh",
                "admin:system:user:view-detail"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user:create"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user:edit",
                "admin:system:user:approve",
                "admin:system:user:lock",
                "admin:system:user:unlock",
                "admin:system:user:reset-totp",
                "admin:system:user:reset-password"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user:delete",
                "admin:system:user:delete-selected"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:user-group:query",
                "admin:system:user-group:reset-query",
                "admin:system:user-group:refresh",
                "admin:system:user-group:view-detail",
                "admin:system:user-group:view-members"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user-group:create"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user-group:edit",
                "admin:system:user-group:add-members",
                "admin:system:user-group:remove-members"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user-group:delete",
                "admin:system:user-group:delete-selected"
            ],
            "resource_key": "admin:system:user-group"
        }
    ]
}$json$::JSONB),
    ('admin:system:developer', '76JJGCBN', 'admin:update:system:developer', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:role:query",
                "admin:system:role:reset-query",
                "admin:system:role:refresh",
                "admin:system:role:view-detail"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:role:create"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:role:edit"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:role:delete",
                "admin:system:role:delete-selected"
            ],
            "resource_key": "admin:system:role"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:action:query",
                "admin:system:action:reset-query",
                "admin:system:action:refresh",
                "admin:system:action:view-detail"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:action:create",
                "admin:system:action:create-group"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:action:edit",
                "admin:system:action:edit-group",
                "admin:system:action:reorder-groups"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:action:delete",
                "admin:system:action:delete-selected",
                "admin:system:action:delete-group"
            ],
            "resource_key": "admin:system:action"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:user:query",
                "admin:system:user:reset-query",
                "admin:system:user:refresh",
                "admin:system:user:view-detail"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user:create"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user:edit",
                "admin:system:user:approve",
                "admin:system:user:lock",
                "admin:system:user:unlock",
                "admin:system:user:reset-totp",
                "admin:system:user:reset-password"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user:delete",
                "admin:system:user:delete-selected"
            ],
            "resource_key": "admin:system:user"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:user-group:query",
                "admin:system:user-group:reset-query",
                "admin:system:user-group:refresh",
                "admin:system:user-group:view-detail",
                "admin:system:user-group:view-members"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user-group:create"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user-group:edit",
                "admin:system:user-group:add-members",
                "admin:system:user-group:remove-members"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user-group:delete",
                "admin:system:user-group:delete-selected"
            ],
            "resource_key": "admin:system:user-group"
        },
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:developer:compare-online",
                "admin:system:developer:refresh"
            ],
            "resource_key": "admin:system:developer"
        },
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:developer:publish"
            ],
            "resource_key": "admin:system:developer"
        }
    ]
}$json$::JSONB),
    ('admin:system:mail-template', '33XPN9T4', 'admin:read:system:mail-template', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "admin:system:mail-template:query",
                "admin:system:mail-template:reset-query",
                "admin:system:mail-template:refresh",
                "admin:system:mail-template:view-detail"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('admin:system:mail-template', 'MLVKJX3Y', 'admin:create:system:mail-template', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:mail-template:create"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('admin:system:mail-template', 'P697B9DB', 'admin:update:system:mail-template', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:mail-template:edit",
                "admin:system:mail-template:publish"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('admin:system:mail-template', 'KFD4YN2N', 'admin:delete:system:mail-template', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:mail-template:delete"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('h5:system:high-risk', '6G49M5KJ', 'h5:all:system:all', $json${
    "bindings": [
        {
            "operation": "*",
            "feature_keys": [],
            "resource_key": "h5:high-risk:all"
        }
    ],
    "permission_scope": "*"
}$json$::JSONB),
    ('h5:system:default', 'LKL6AL6T', 'h5:default:system:default', $json${
    "builtin": "default",
    "feature_keys": [
        "h5:account:profile:default-access",
        "h5:msg:inbox:default-access",
        "h5:default:session:access"
    ],
    "resource_keys": [
        "h5:account:profile",
        "h5:msg:inbox",
        "h5:default:session",
        "h5:dashboard:overview"
    ]
}$json$::JSONB),
    ('h5:dashboard:overview', 'Q4N75PLG', 'h5:read:dashboard:overview', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "h5:dashboard:overview"
        }
    ]
}$json$::JSONB),
    ('h5:system:user', '72SSXM9Y', 'h5:read:system:user', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:user:query",
                "h5:system:user:reset-query",
                "h5:system:user:refresh",
                "h5:system:user:view-detail"
            ],
            "resource_key": "h5:system:user"
        }
    ]
}$json$::JSONB),
    ('h5:system:user', 'BJ48NV78', 'h5:create:system:user', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user:create"
            ],
            "resource_key": "h5:system:user"
        }
    ]
}$json$::JSONB),
    ('h5:system:user', 'V35BBSPC', 'h5:update:system:user', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user:edit",
                "h5:system:user:approve",
                "h5:system:user:lock",
                "h5:system:user:unlock",
                "h5:system:user:reset-totp",
                "h5:system:user:reset-password"
            ],
            "resource_key": "h5:system:user"
        }
    ]
}$json$::JSONB),
    ('h5:system:user', 'AKX2EYL2', 'h5:delete:system:user', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user:delete",
                "h5:system:user:delete-selected"
            ],
            "resource_key": "h5:system:user"
        }
    ]
}$json$::JSONB),
    ('h5:system:user-group', 'X8RNK6Y2', 'h5:read:system:user-group', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:user-group:query",
                "h5:system:user-group:reset-query",
                "h5:system:user-group:refresh",
                "h5:system:user-group:view-detail",
                "h5:system:user-group:view-members"
            ],
            "resource_key": "h5:system:user-group"
        }
    ]
}$json$::JSONB),
    ('h5:system:user-group', 'TYH4E3FK', 'h5:create:system:user-group', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user-group:create"
            ],
            "resource_key": "h5:system:user-group"
        }
    ]
}$json$::JSONB),
    ('h5:system:user-group', 'BRH3A8N3', 'h5:update:system:user-group', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user-group:edit",
                "h5:system:user-group:add-members",
                "h5:system:user-group:remove-members"
            ],
            "resource_key": "h5:system:user-group"
        }
    ]
}$json$::JSONB),
    ('h5:system:user-group', '6ADQNPFE', 'h5:delete:system:user-group', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user-group:delete",
                "h5:system:user-group:delete-selected"
            ],
            "resource_key": "h5:system:user-group"
        }
    ]
}$json$::JSONB),
    ('h5:system:role', '8A4H687W', 'h5:read:system:role', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:role:query",
                "h5:system:role:reset-query",
                "h5:system:role:refresh",
                "h5:system:role:view-detail"
            ],
            "resource_key": "h5:system:role"
        }
    ]
}$json$::JSONB),
    ('h5:system:role', '6HABG7NX', 'h5:create:system:role', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:role:create"
            ],
            "resource_key": "h5:system:role"
        }
    ]
}$json$::JSONB),
    ('h5:system:role', '755AX332', 'h5:update:system:role', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:role:edit"
            ],
            "resource_key": "h5:system:role"
        }
    ]
}$json$::JSONB),
    ('h5:system:role', '92GNYRC2', 'h5:delete:system:role', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:role:delete",
                "h5:system:role:delete-selected"
            ],
            "resource_key": "h5:system:role"
        }
    ]
}$json$::JSONB),
    ('h5:system:action', 'FFS2P7PD', 'h5:read:system:action', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:action:query",
                "h5:system:action:reset-query",
                "h5:system:action:refresh",
                "h5:system:action:view-detail"
            ],
            "resource_key": "h5:system:action"
        }
    ]
}$json$::JSONB),
    ('h5:system:action', 'KCPB32CC', 'h5:create:system:action', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:action:create",
                "h5:system:action:create-group"
            ],
            "resource_key": "h5:system:action"
        }
    ]
}$json$::JSONB),
    ('h5:system:action', 'GAGMB2C8', 'h5:update:system:action', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:action:edit",
                "h5:system:action:reorder-groups",
                "h5:system:action:edit-group"
            ],
            "resource_key": "h5:system:action"
        }
    ]
}$json$::JSONB),
    ('h5:system:action', 'CG6NRP8G', 'h5:delete:system:action', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:action:delete",
                "h5:system:action:delete-selected",
                "h5:system:action:delete-group"
            ],
            "resource_key": "h5:system:action"
        }
    ]
}$json$::JSONB),
    ('h5:system:dictionary', 'S5NYTQH9', 'h5:read:system:dictionary', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:dictionary:query",
                "h5:system:dictionary:reset-query",
                "h5:system:dictionary:refresh",
                "h5:system:dictionary:view-detail"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('h5:system:dictionary', 'EETFLJD2', 'h5:create:system:dictionary', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:dictionary:create"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('h5:system:dictionary', 'A4KHJ8GB', 'h5:update:system:dictionary', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:dictionary:edit"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('h5:system:dictionary', 'SPPCC6BD', 'h5:delete:system:dictionary', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:dictionary:delete",
                "h5:system:dictionary:delete-selected"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ]
}$json$::JSONB),
    ('h5:system:msg', 'K34NPW42', 'h5:read:system:msg', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:msg:query",
                "h5:system:msg:reset-query",
                "h5:system:msg:refresh",
                "h5:system:msg:view-detail"
            ],
            "resource_key": "h5:system:msg"
        }
    ]
}$json$::JSONB),
    ('h5:system:msg', 'FRX6MKDY', 'h5:create:system:msg', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:msg:send"
            ],
            "resource_key": "h5:system:msg"
        }
    ]
}$json$::JSONB),
    ('h5:system:msg', 'MWNFS64R', 'h5:delete:system:msg', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:msg:delete",
                "h5:system:msg:delete-selected"
            ],
            "resource_key": "h5:system:msg"
        }
    ]
}$json$::JSONB),
    ('h5:audit:login', 'KSDEMR5S', 'h5:read:audit:login', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:audit:login:query",
                "h5:audit:login:reset-query",
                "h5:audit:login:refresh",
                "h5:audit:login:view-detail",
                "h5:audit:login:export-report"
            ],
            "resource_key": "h5:audit:login"
        }
    ]
}$json$::JSONB),
    ('h5:audit:operation', 'T45TB597', 'h5:read:audit:operation', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:audit:operation:query",
                "h5:audit:operation:reset-query",
                "h5:audit:operation:refresh",
                "h5:audit:operation:view-detail",
                "h5:audit:operation:export-report"
            ],
            "resource_key": "h5:audit:operation"
        }
    ]
}$json$::JSONB),
    ('h5:dashboard:workspace', 'VTYV3JKG', 'h5:read:dashboard:workspace', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "h5:dashboard:workspace"
        }
    ]
}$json$::JSONB),
    ('h5:system:high-risk', 'KBK94SRP', 'h5:grant:system:permission-admin', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:role:query",
                "h5:system:role:reset-query",
                "h5:system:role:refresh",
                "h5:system:role:view-detail"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:role:create"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:role:edit"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:role:delete",
                "h5:system:role:delete-selected"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:action:query",
                "h5:system:action:reset-query",
                "h5:system:action:refresh",
                "h5:system:action:view-detail"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:action:create",
                "h5:system:action:create-group"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:action:edit",
                "h5:system:action:edit-group",
                "h5:system:action:reorder-groups"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:action:delete",
                "h5:system:action:delete-selected",
                "h5:system:action:delete-group"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:user:query",
                "h5:system:user:reset-query",
                "h5:system:user:refresh",
                "h5:system:user:view-detail"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user:create"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user:edit",
                "h5:system:user:approve",
                "h5:system:user:lock",
                "h5:system:user:unlock",
                "h5:system:user:reset-totp",
                "h5:system:user:reset-password"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user:delete",
                "h5:system:user:delete-selected"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:user-group:query",
                "h5:system:user-group:reset-query",
                "h5:system:user-group:refresh",
                "h5:system:user-group:view-detail",
                "h5:system:user-group:view-members"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user-group:create"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user-group:edit",
                "h5:system:user-group:add-members",
                "h5:system:user-group:remove-members"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user-group:delete",
                "h5:system:user-group:delete-selected"
            ],
            "resource_key": "h5:system:user-group"
        }
    ]
}$json$::JSONB),
    ('h5:system:developer', 'Q5WX9453', 'h5:update:system:developer', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:role:query",
                "h5:system:role:reset-query",
                "h5:system:role:refresh",
                "h5:system:role:view-detail"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:role:create"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:role:edit"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:role:delete",
                "h5:system:role:delete-selected"
            ],
            "resource_key": "h5:system:role"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:action:query",
                "h5:system:action:reset-query",
                "h5:system:action:refresh",
                "h5:system:action:view-detail"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:action:create",
                "h5:system:action:create-group"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:action:edit",
                "h5:system:action:edit-group",
                "h5:system:action:reorder-groups"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:action:delete",
                "h5:system:action:delete-selected",
                "h5:system:action:delete-group"
            ],
            "resource_key": "h5:system:action"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:user:query",
                "h5:system:user:reset-query",
                "h5:system:user:refresh",
                "h5:system:user:view-detail"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user:create"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user:edit",
                "h5:system:user:approve",
                "h5:system:user:lock",
                "h5:system:user:unlock",
                "h5:system:user:reset-totp",
                "h5:system:user:reset-password"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user:delete",
                "h5:system:user:delete-selected"
            ],
            "resource_key": "h5:system:user"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:user-group:query",
                "h5:system:user-group:reset-query",
                "h5:system:user-group:refresh",
                "h5:system:user-group:view-detail",
                "h5:system:user-group:view-members"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user-group:create"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user-group:edit",
                "h5:system:user-group:add-members",
                "h5:system:user-group:remove-members"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user-group:delete",
                "h5:system:user-group:delete-selected"
            ],
            "resource_key": "h5:system:user-group"
        },
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:developer:compare-online",
                "h5:system:developer:refresh"
            ],
            "resource_key": "h5:system:developer"
        },
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:developer:publish"
            ],
            "resource_key": "h5:system:developer"
        }
    ]
}$json$::JSONB),
    ('h5:system:mail-template', '8K9D5FG6', 'h5:read:system:mail-template', $json${
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [
                "h5:system:mail-template:query",
                "h5:system:mail-template:reset-query",
                "h5:system:mail-template:refresh",
                "h5:system:mail-template:view-detail"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('h5:system:mail-template', 'X7ARHHAT', 'h5:create:system:mail-template', $json${
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:mail-template:create"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('h5:system:mail-template', 'TE7SWCGA', 'h5:update:system:mail-template', $json${
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:mail-template:edit",
                "h5:system:mail-template:publish"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('h5:system:mail-template', 'T4BNE2JN', 'h5:delete:system:mail-template', $json${
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:mail-template:delete"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ]
}$json$::JSONB),
    ('mini:system:high-risk', 'K9M7PW3X', 'mini:all:system:all', $json${
    "bindings": [
        {
            "operation": "*",
            "feature_keys": [],
            "resource_key": "mini:high-risk:all"
        }
    ],
    "permission_scope": "*"
}$json$::JSONB),
    ('app:system:high-risk', 'R4N8TV2Y', 'app:all:system:all', $json${
    "bindings": [
        {
            "operation": "*",
            "feature_keys": [],
            "resource_key": "app:high-risk:all"
        }
    ],
    "permission_scope": "*"
}$json$::JSONB);

-- +migrate Down
-- Undo only the table seeded above. DELETE avoids requiring action relation tables
-- (which reference t_action) to participate in a TRUNCATE.
DELETE FROM t_action;

SELECT setval(pg_get_serial_sequence('t_action', 'id'), 1, FALSE);
