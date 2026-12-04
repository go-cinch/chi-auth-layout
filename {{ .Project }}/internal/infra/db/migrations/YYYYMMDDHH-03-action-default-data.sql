-- +migrate Up
-- Final action definitions. Codes remain stable assignment identities; words and
-- multilingual action keys identify each scope:operation:module:resource.
-- Binding-backed actions resolve their UI and endpoints from the current resource catalog on read.
INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (1, 'admin:system:high-risk', 'M6TG8SR9', 'admin:all:system:all', '{
    "ui": [],
    "bindings": [
        {
            "operation": "*",
            "feature_keys": [],
            "resource_key": "admin:high-risk:all"
        }
    ],
    "endpoints": [],
    "feature_keys": null,
    "permission_scope": "*"
}'::JSONB),
    (2, 'admin:system:default', 'B7RP4HYW', 'admin:default:system:default', '{
    "ui": [],
    "builtin": "default",
    "endpoints": [],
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
}'::JSONB),
    (3, 'admin:dashboard:overview', '35VY9TRL', 'admin:read:dashboard:overview', '{
    "ui": [
        {
            "menu_key": "admin:menu:dashboard:overview",
            "menu_path": "/dashboard/overview",
            "page_entry": true,
            "button_keys": [],
            "parent_menu_key": "admin:menu:dashboard"
        }
    ],
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "admin:dashboard:overview"
        }
    ],
    "endpoints": []
}'::JSONB),
    (4, 'admin:system:user', 'Y6RW5544', 'admin:read:system:user', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user",
            "menu_path": "/system/user",
            "page_entry": true,
            "button_keys": [
                "admin:btn:system:user:query",
                "admin:btn:system:user:reset-query",
                "admin:btn:system:user:refresh",
                "admin:btn:system:user:view-detail"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/user",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/user/summary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/user/{id}",
            "method": "GET",
            "protocol": "http"
        }
    ],
    "feature_keys": null
}'::JSONB),
    (5, 'admin:system:user', 'PMWSQYY5', 'admin:create:system:user', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user",
            "menu_path": "/system/user",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:user:create"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user:create"
            ],
            "resource_key": "admin:system:user"
        }
    ],
    "endpoints": [
        {
            "path": "/user",
            "method": "POST",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (6, 'admin:system:user', 'R2LTBEEG', 'admin:update:system:user', '{
    "ui": [],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:user:edit",
                "admin:system:user:approve",
                "admin:system:user:lock",
                "admin:system:user:unlock",
                "admin:system:user:reset-password"
            ],
            "resource_key": "admin:system:user"
        }
    ],
    "endpoints": []
}'::JSONB),
    (7, 'admin:system:user', 'JBVF9YWV', 'admin:delete:system:user', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user",
            "menu_path": "/system/user",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:user:delete",
                "admin:btn:system:user:delete-selected"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user:delete",
                "admin:system:user:delete-selected"
            ],
            "resource_key": "admin:system:user"
        }
    ],
    "endpoints": [
        {
            "path": "/user/{id}",
            "method": "DELETE",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (8, 'admin:system:user-group', 'F9PEAFVW', 'admin:read:system:user-group', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user-group",
            "menu_path": "/system/user-group",
            "page_entry": true,
            "button_keys": [
                "admin:btn:system:user-group:query",
                "admin:btn:system:user-group:reset-query",
                "admin:btn:system:user-group:refresh",
                "admin:btn:system:user-group:view-detail",
                "admin:btn:system:user-group:view-members"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/user-group",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/user-group/summary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/user-group/{id}",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/user-group/{id}/member",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (9, 'admin:system:user-group', 'VLN9HX2E', 'admin:create:system:user-group', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user-group",
            "menu_path": "/system/user-group",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:user-group:create"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:user-group:create"
            ],
            "resource_key": "admin:system:user-group"
        }
    ],
    "endpoints": [
        {
            "path": "/user-group",
            "method": "POST",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (10, 'admin:system:user-group', 'K4AQMSC6', 'admin:update:system:user-group', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user-group",
            "menu_path": "/system/user-group",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:user-group:edit",
                "admin:btn:system:user-group:add-members",
                "admin:btn:system:user-group:remove-members"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/user-group/{id}",
            "method": "PATCH",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (11, 'admin:system:user-group', 'B2VYAELW', 'admin:delete:system:user-group', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:user-group",
            "menu_path": "/system/user-group",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:user-group:delete",
                "admin:btn:system:user-group:delete-selected"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:user-group:delete",
                "admin:system:user-group:delete-selected"
            ],
            "resource_key": "admin:system:user-group"
        }
    ],
    "endpoints": [
        {
            "path": "/user-group/{id}",
            "method": "DELETE",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (12, 'admin:system:role', 'XXY567KR', 'admin:read:system:role', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:role",
            "menu_path": "/system/role",
            "page_entry": true,
            "button_keys": [
                "admin:btn:system:role:query",
                "admin:btn:system:role:reset-query",
                "admin:btn:system:role:refresh",
                "admin:btn:system:role:view-detail"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/role",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/role/summary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/role/{id}",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (13, 'admin:system:role', '3V5GWBQT', 'admin:create:system:role', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:role",
            "menu_path": "/system/role",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:role:create"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:role:create"
            ],
            "resource_key": "admin:system:role"
        }
    ],
    "endpoints": [
        {
            "path": "/role",
            "method": "POST",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (14, 'admin:system:role', 'QYALLJEG', 'admin:update:system:role', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:role",
            "menu_path": "/system/role",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:role:edit"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:role:edit"
            ],
            "resource_key": "admin:system:role"
        }
    ],
    "endpoints": [
        {
            "path": "/role/{id}",
            "method": "PATCH",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (15, 'admin:system:role', 'K5VF772F', 'admin:delete:system:role', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:role",
            "menu_path": "/system/role",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:role:delete",
                "admin:btn:system:role:delete-selected"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:role:delete",
                "admin:system:role:delete-selected"
            ],
            "resource_key": "admin:system:role"
        }
    ],
    "endpoints": [
        {
            "path": "/role/{id}",
            "method": "DELETE",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (16, 'admin:system:action', 'E66VGBKA', 'admin:read:system:action', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:action",
            "menu_path": "/system/action",
            "page_entry": true,
            "button_keys": [
                "admin:btn:system:action:query",
                "admin:btn:system:action:reset-query",
                "admin:btn:system:action:refresh",
                "admin:btn:system:action:view-detail"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/action",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/action/catalog",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/action/group",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/action/summary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/action/{id}",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (17, 'admin:system:action', '5RNWYB4S', 'admin:create:system:action', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:action:create",
                "admin:system:action:create-group"
            ],
            "resource_key": "admin:system:action"
        }
    ],
    "endpoints": []
}'::JSONB),
    (18, 'admin:system:action', 'TW535HD8', 'admin:update:system:action', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB),
    (19, 'admin:system:action', 'V75R23SD', 'admin:delete:system:action', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB),
    (24, 'admin:system:dictionary', 'H3HW2LEB', 'admin:read:system:dictionary', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:dictionary",
            "menu_path": "/system/dictionary",
            "page_entry": true,
            "button_keys": [
                "admin:btn:system:dictionary:query",
                "admin:btn:system:dictionary:reset-query",
                "admin:btn:system:dictionary:refresh",
                "admin:btn:system:dictionary:view-detail"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/dictionary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/dictionary/summary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/dictionary/{id}",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (25, 'admin:system:dictionary', 'HED6QQTL', 'admin:create:system:dictionary', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:dictionary",
            "menu_path": "/system/dictionary",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:dictionary:create"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:dictionary:create"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ],
    "endpoints": [
        {
            "path": "/dictionary",
            "method": "POST",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (26, 'admin:system:dictionary', 'E3WB6LE7', 'admin:update:system:dictionary', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:dictionary",
            "menu_path": "/system/dictionary",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:dictionary:edit"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:dictionary:edit"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ],
    "endpoints": [
        {
            "path": "/dictionary/{id}",
            "method": "PATCH",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (27, 'admin:system:dictionary', 'MCHJ3RY3', 'admin:delete:system:dictionary', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:dictionary",
            "menu_path": "/system/dictionary",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:dictionary:delete",
                "admin:btn:system:dictionary:delete-selected"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:dictionary:delete",
                "admin:system:dictionary:delete-selected"
            ],
            "resource_key": "admin:system:dictionary"
        }
    ],
    "endpoints": [
        {
            "path": "/dictionary/{id}",
            "method": "DELETE",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (28, 'admin:system:msg', 'JJNWC246', 'admin:read:system:msg', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:msg",
            "menu_path": "/system/msg",
            "page_entry": true,
            "button_keys": [
                "admin:btn:system:msg:query",
                "admin:btn:system:msg:reset-query",
                "admin:btn:system:msg:refresh",
                "admin:btn:system:msg:view-detail"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/msg/sent",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/msg/sent/summary",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/msg/sent/{id}",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (29, 'admin:system:msg', '9TS8JETG', 'admin:create:system:msg', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:msg",
            "menu_path": "/system/msg",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:msg:send"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:msg:send"
            ],
            "resource_key": "admin:system:msg"
        }
    ],
    "endpoints": [
        {
            "path": "/msg/recipient-option",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/msg",
            "method": "POST",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (30, 'admin:system:msg', 'SNP225K5', 'admin:delete:system:msg', '{
    "ui": [
        {
            "menu_key": "admin:menu:system:msg",
            "menu_path": "/system/msg",
            "page_entry": false,
            "button_keys": [
                "admin:btn:system:msg:delete",
                "admin:btn:system:msg:delete-selected"
            ],
            "parent_menu_key": "admin:menu:system"
        }
    ],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:msg:delete",
                "admin:system:msg:delete-selected"
            ],
            "resource_key": "admin:system:msg"
        }
    ],
    "endpoints": [
        {
            "path": "/msg/sent/{id}",
            "method": "DELETE",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (31, 'admin:audit:login', '47WDGP7H', 'admin:read:audit:login', '{
    "ui": [
        {
            "menu_key": "admin:menu:audit:login",
            "menu_path": "/audit/login",
            "page_entry": true,
            "button_keys": [
                "admin:btn:audit:login:query",
                "admin:btn:audit:login:reset-query",
                "admin:btn:audit:login:refresh",
                "admin:btn:audit:login:view-detail",
                "admin:btn:audit:login:export-report"
            ],
            "parent_menu_key": "admin:menu:audit"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/audit/login",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/login/detail/{id}",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/login/export",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/login/option",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/login/summary",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (33, 'admin:audit:operation', 'GW3JY8SJ', 'admin:read:audit:operation', '{
    "ui": [
        {
            "menu_key": "admin:menu:audit:operation",
            "menu_path": "/audit/operation",
            "page_entry": true,
            "button_keys": [
                "admin:btn:audit:operation:query",
                "admin:btn:audit:operation:reset-query",
                "admin:btn:audit:operation:refresh",
                "admin:btn:audit:operation:view-detail",
                "admin:btn:audit:operation:export-report"
            ],
            "parent_menu_key": "admin:menu:audit"
        }
    ],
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
    ],
    "endpoints": [
        {
            "path": "/audit/operation",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/operation/detail/{id}",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/operation/export",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/operation/option",
            "method": "GET",
            "protocol": "http"
        },
        {
            "path": "/audit/operation/summary",
            "method": "GET",
            "protocol": "http"
        }
    ]
}'::JSONB),
    (35, 'admin:dashboard:workspace', 'SKFRSH2E', 'admin:read:dashboard:workspace', '{
    "ui": [
        {
            "menu_key": "admin:menu:dashboard:workspace",
            "menu_path": "/dashboard/workspace",
            "page_entry": true,
            "button_keys": [],
            "parent_menu_key": "admin:menu:dashboard"
        }
    ],
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "admin:dashboard:workspace"
        }
    ],
    "endpoints": []
}'::JSONB),
    (36, 'admin:system:high-risk', 'HFSNA574', 'admin:grant:system:permission-admin', '{
    "ui": [],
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
    ],
    "endpoints": [],
    "feature_keys": null
}'::JSONB),
    (37, 'admin:system:developer', '76JJGCBN', 'admin:update:system:developer', '{
    "ui": [],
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
    ],
    "endpoints": [],
    "feature_keys": null
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (38, 'admin:system:mail-template', '7MTRD234', 'admin:read:system:mail-template', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (39, 'admin:system:mail-template', '7MTCR234', 'admin:create:system:mail-template', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "admin:system:mail-template:create"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (40, 'admin:system:mail-template', '7MTED234', 'admin:update:system:mail-template', '{
    "ui": [],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "admin:system:mail-template:edit",
                "admin:system:mail-template:publish"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (41, 'admin:system:mail-template', '7MTDL234', 'admin:delete:system:mail-template', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "admin:system:mail-template:delete"
            ],
            "resource_key": "admin:system:mail-template"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (42, 'h5:system:high-risk', '6G49M5KJ', 'h5:all:system:all', '{
    "ui": [],
    "bindings": [
        {
            "operation": "*",
            "feature_keys": [],
            "resource_key": "h5:high-risk:all"
        }
    ],
    "endpoints": [],
    "feature_keys": null,
    "permission_scope": "*"
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (43, 'h5:system:default', 'LKL6AL6T', 'h5:default:system:default', '{
    "ui": [],
    "builtin": "default",
    "endpoints": [],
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
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (44, 'h5:dashboard:overview', 'Q4N75PLG', 'h5:read:dashboard:overview', '{
    "ui": [],
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "h5:dashboard:overview"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (45, 'h5:system:user', '72SSXM9Y', 'h5:read:system:user', '{
    "ui": [],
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
    ],
    "endpoints": [],
    "feature_keys": null
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (46, 'h5:system:user', 'BJ48NV78', 'h5:create:system:user', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user:create"
            ],
            "resource_key": "h5:system:user"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (47, 'h5:system:user', 'V35BBSPC', 'h5:update:system:user', '{
    "ui": [],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:user:edit",
                "h5:system:user:approve",
                "h5:system:user:lock",
                "h5:system:user:unlock",
                "h5:system:user:reset-password"
            ],
            "resource_key": "h5:system:user"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (48, 'h5:system:user', 'AKX2EYL2', 'h5:delete:system:user', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user:delete",
                "h5:system:user:delete-selected"
            ],
            "resource_key": "h5:system:user"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (49, 'h5:system:user-group', 'X8RNK6Y2', 'h5:read:system:user-group', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (50, 'h5:system:user-group', 'TYH4E3FK', 'h5:create:system:user-group', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:user-group:create"
            ],
            "resource_key": "h5:system:user-group"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (51, 'h5:system:user-group', 'BRH3A8N3', 'h5:update:system:user-group', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (52, 'h5:system:user-group', '6ADQNPFE', 'h5:delete:system:user-group', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:user-group:delete",
                "h5:system:user-group:delete-selected"
            ],
            "resource_key": "h5:system:user-group"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (53, 'h5:system:role', '8A4H687W', 'h5:read:system:role', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (54, 'h5:system:role', '6HABG7NX', 'h5:create:system:role', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:role:create"
            ],
            "resource_key": "h5:system:role"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (55, 'h5:system:role', '755AX332', 'h5:update:system:role', '{
    "ui": [],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:role:edit"
            ],
            "resource_key": "h5:system:role"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (56, 'h5:system:role', '92GNYRC2', 'h5:delete:system:role', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:role:delete",
                "h5:system:role:delete-selected"
            ],
            "resource_key": "h5:system:role"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (57, 'h5:system:action', 'FFS2P7PD', 'h5:read:system:action', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (58, 'h5:system:action', 'KCPB32CC', 'h5:create:system:action', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:action:create",
                "h5:system:action:create-group"
            ],
            "resource_key": "h5:system:action"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (59, 'h5:system:action', 'GAGMB2C8', 'h5:update:system:action', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (60, 'h5:system:action', 'CG6NRP8G', 'h5:delete:system:action', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (61, 'h5:system:dictionary', 'S5NYTQH9', 'h5:read:system:dictionary', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (62, 'h5:system:dictionary', 'EETFLJD2', 'h5:create:system:dictionary', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:dictionary:create"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (63, 'h5:system:dictionary', 'A4KHJ8GB', 'h5:update:system:dictionary', '{
    "ui": [],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:dictionary:edit"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (64, 'h5:system:dictionary', 'SPPCC6BD', 'h5:delete:system:dictionary', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:dictionary:delete",
                "h5:system:dictionary:delete-selected"
            ],
            "resource_key": "h5:system:dictionary"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (65, 'h5:system:msg', 'K34NPW42', 'h5:read:system:msg', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (66, 'h5:system:msg', 'FRX6MKDY', 'h5:create:system:msg', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:msg:send"
            ],
            "resource_key": "h5:system:msg"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (67, 'h5:system:msg', 'MWNFS64R', 'h5:delete:system:msg', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:msg:delete",
                "h5:system:msg:delete-selected"
            ],
            "resource_key": "h5:system:msg"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (68, 'h5:audit:login', 'KSDEMR5S', 'h5:read:audit:login', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (69, 'h5:audit:operation', 'T45TB597', 'h5:read:audit:operation', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (70, 'h5:dashboard:workspace', 'VTYV3JKG', 'h5:read:dashboard:workspace', '{
    "ui": [],
    "bindings": [
        {
            "operation": "read",
            "feature_keys": [],
            "resource_key": "h5:dashboard:workspace"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (71, 'h5:system:high-risk', 'KBK94SRP', 'h5:grant:system:permission-admin', '{
    "ui": [],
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
    ],
    "endpoints": [],
    "feature_keys": null
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (72, 'h5:system:developer', 'Q5WX9453', 'h5:update:system:developer', '{
    "ui": [],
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
    ],
    "endpoints": [],
    "feature_keys": null
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (73, 'h5:system:mail-template', '8K9D5FG6', 'h5:read:system:mail-template', '{
    "ui": [],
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
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (74, 'h5:system:mail-template', 'X7ARHHAT', 'h5:create:system:mail-template', '{
    "ui": [],
    "bindings": [
        {
            "operation": "create",
            "feature_keys": [
                "h5:system:mail-template:create"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (75, 'h5:system:mail-template', 'TE7SWCGA', 'h5:update:system:mail-template', '{
    "ui": [],
    "bindings": [
        {
            "operation": "update",
            "feature_keys": [
                "h5:system:mail-template:edit",
                "h5:system:mail-template:publish"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ],
    "endpoints": []
}'::JSONB);

INSERT INTO t_action (id, action_group, code, word, config) VALUES
    (76, 'h5:system:mail-template', 'T4BNE2JN', 'h5:delete:system:mail-template', '{
    "ui": [],
    "bindings": [
        {
            "operation": "delete",
            "feature_keys": [
                "h5:system:mail-template:delete"
            ],
            "resource_key": "h5:system:mail-template"
        }
    ],
    "endpoints": []
}'::JSONB);

SELECT setval(pg_get_serial_sequence('t_action', 'id'), (SELECT MAX(id) FROM t_action), TRUE);

-- +migrate Down
TRUNCATE TABLE t_action RESTART IDENTITY;
