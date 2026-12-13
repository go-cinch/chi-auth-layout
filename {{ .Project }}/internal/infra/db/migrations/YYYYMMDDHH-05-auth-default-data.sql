-- +migrate Up
-- Required super account and role in both seed modes.
-- Assignment codes reference action definitions seeded by 04-action-default-data.sql.
INSERT INTO t_role (name, word) VALUES
    ('Super', 'super');

INSERT INTO t_role_action_relation (role_id, action_id)
SELECT r.id, a.id
FROM (VALUES
    ('super', '{M6TG8SR9,6G49M5KJ,K9M7PW3X,R4N8TV2Y}'::TEXT[])
) AS v(role_word, codes)
JOIN t_role AS r ON r.word = v.role_word
CROSS JOIN LATERAL UNNEST(v.codes) AS assigned(code)
JOIN t_action AS a ON a.code = assigned.code
ORDER BY r.id, a.id;

-- The initial super password is super.
INSERT INTO t_user (role_id, username, code, status)
SELECT r.id, v.username, v.code, v.status
FROM (VALUES
    ('super', 'super', 'RWBAAHC5', 1)
) AS v(role_word, username, code, status)
LEFT JOIN t_role AS r ON r.word = v.role_word;

INSERT INTO t_user_action_relation (user_id, action_id)
SELECT u.id, a.id
FROM (VALUES
    ('super', '{B7RP4HYW,LKL6AL6T}'::TEXT[])
) AS v(username, codes)
JOIN t_user AS u ON u.username = v.username
CROSS JOIN LATERAL UNNEST(v.codes) AS assigned(code)
JOIN t_action AS a ON a.code = assigned.code
ORDER BY u.id, a.id;

INSERT INTO t_user_security (user_id, password_hash)
SELECT u.id, v.password_hash
FROM (VALUES
    ('super', '$2a$10$Wx41MADqB3kuLD/bdD8DIeph55Oeo9HABKGt2p2ilqdkHAfZ7EGPm')
) AS v(username, password_hash)
JOIN t_user AS u ON u.username = v.username;

{{ if not .Computed.only_super_final -}}
-- Additional example identities are included only when only_super=false.
INSERT INTO t_role (name, word) VALUES
    ('Guest', 'guest'),
    ('Admin', 'admin'),
    ('Developer', 'developer'),
    ('Operator', 'operator');

INSERT INTO t_role_action_relation (role_id, action_id)
SELECT r.id, a.id
FROM (VALUES
    ('guest', '{35VY9TRL,Q4N75PLG}'::TEXT[]),
    ('admin', '{B7RP4HYW,35VY9TRL,Y6RW5544,PMWSQYY5,R2LTBEEG,JBVF9YWV,F9PEAFVW,VLN9HX2E,K4AQMSC6,B2VYAELW,XXY567KR,3V5GWBQT,QYALLJEG,K5VF772F,E66VGBKA,5RNWYB4S,TW535HD8,V75R23SD,JJNWC246,9TS8JETG,SNP225K5,47WDGP7H,GW3JY8SJ,SKFRSH2E,HFSNA574,33XPN9T4,MLVKJX3Y,P697B9DB,KFD4YN2N,Q4N75PLG,72SSXM9Y,BJ48NV78,V35BBSPC,AKX2EYL2,X8RNK6Y2,TYH4E3FK,BRH3A8N3,6ADQNPFE,8A4H687W,6HABG7NX,755AX332,92GNYRC2,FFS2P7PD,KCPB32CC,GAGMB2C8,CG6NRP8G,K34NPW42,FRX6MKDY,MWNFS64R,KSDEMR5S,T45TB597,VTYV3JKG,KBK94SRP,8K9D5FG6,X7ARHHAT,TE7SWCGA,T4BNE2JN}'::TEXT[]),
    ('developer', '{B7RP4HYW,35VY9TRL,Y6RW5544,PMWSQYY5,R2LTBEEG,JBVF9YWV,F9PEAFVW,VLN9HX2E,K4AQMSC6,B2VYAELW,XXY567KR,3V5GWBQT,QYALLJEG,K5VF772F,E66VGBKA,5RNWYB4S,TW535HD8,V75R23SD,H3HW2LEB,HED6QQTL,E3WB6LE7,MCHJ3RY3,JJNWC246,9TS8JETG,SNP225K5,47WDGP7H,GW3JY8SJ,SKFRSH2E,HFSNA574,76JJGCBN,33XPN9T4,MLVKJX3Y,P697B9DB,KFD4YN2N,Q4N75PLG,72SSXM9Y,BJ48NV78,V35BBSPC,AKX2EYL2,X8RNK6Y2,TYH4E3FK,BRH3A8N3,6ADQNPFE,8A4H687W,6HABG7NX,755AX332,92GNYRC2,FFS2P7PD,KCPB32CC,GAGMB2C8,CG6NRP8G,S5NYTQH9,EETFLJD2,A4KHJ8GB,SPPCC6BD,K34NPW42,FRX6MKDY,MWNFS64R,KSDEMR5S,T45TB597,VTYV3JKG,KBK94SRP,Q5WX9453,8K9D5FG6,X7ARHHAT,TE7SWCGA,T4BNE2JN}'::TEXT[]),
    ('operator', '{B7RP4HYW,SKFRSH2E,VTYV3JKG}'::TEXT[])
) AS v(role_word, codes)
JOIN t_role AS r ON r.word = v.role_word
CROSS JOIN LATERAL UNNEST(v.codes) AS assigned(code)
JOIN t_action AS a ON a.code = assigned.code
ORDER BY r.id, a.id;

-- Demo groups cover all ordinary admin pages, including workspace, dictionaries,
-- message management and both audit pages. Developer/catalog publishing remains
-- a separate capability of the Developer role, never implied by a demo tier.
-- Read Only: read. Read Write: read/create/update/delete. No Delete: read/create/update.
-- Personal account, inbox and session defaults remain assigned directly below.
INSERT INTO t_user_group (name, word) VALUES
    ('Read Only', 'readonly'),
    ('Read Write', 'write'),
    ('No Delete', 'nodelete');

INSERT INTO t_user_group_action_relation (user_group_id, action_id)
SELECT g.id, a.id
FROM (VALUES
    ('readonly', '{35VY9TRL,SKFRSH2E,Y6RW5544,F9PEAFVW,XXY567KR,E66VGBKA,H3HW2LEB,JJNWC246,47WDGP7H,GW3JY8SJ,33XPN9T4,Q4N75PLG,72SSXM9Y,X8RNK6Y2,8A4H687W,FFS2P7PD,S5NYTQH9,K34NPW42,KSDEMR5S,T45TB597,VTYV3JKG,8K9D5FG6}'::TEXT[]),
    ('write', '{35VY9TRL,SKFRSH2E,Y6RW5544,PMWSQYY5,R2LTBEEG,JBVF9YWV,F9PEAFVW,VLN9HX2E,K4AQMSC6,B2VYAELW,XXY567KR,3V5GWBQT,QYALLJEG,K5VF772F,E66VGBKA,5RNWYB4S,TW535HD8,V75R23SD,H3HW2LEB,HED6QQTL,E3WB6LE7,MCHJ3RY3,JJNWC246,9TS8JETG,SNP225K5,47WDGP7H,GW3JY8SJ,33XPN9T4,MLVKJX3Y,P697B9DB,KFD4YN2N,Q4N75PLG,72SSXM9Y,BJ48NV78,V35BBSPC,AKX2EYL2,X8RNK6Y2,TYH4E3FK,BRH3A8N3,6ADQNPFE,8A4H687W,6HABG7NX,755AX332,92GNYRC2,FFS2P7PD,KCPB32CC,GAGMB2C8,CG6NRP8G,S5NYTQH9,EETFLJD2,A4KHJ8GB,SPPCC6BD,K34NPW42,FRX6MKDY,MWNFS64R,KSDEMR5S,T45TB597,VTYV3JKG,8K9D5FG6,X7ARHHAT,TE7SWCGA,T4BNE2JN}'::TEXT[]),
    ('nodelete', '{35VY9TRL,SKFRSH2E,Y6RW5544,PMWSQYY5,R2LTBEEG,F9PEAFVW,VLN9HX2E,K4AQMSC6,XXY567KR,3V5GWBQT,QYALLJEG,E66VGBKA,5RNWYB4S,TW535HD8,H3HW2LEB,HED6QQTL,E3WB6LE7,JJNWC246,9TS8JETG,47WDGP7H,GW3JY8SJ,33XPN9T4,MLVKJX3Y,P697B9DB,Q4N75PLG,72SSXM9Y,BJ48NV78,V35BBSPC,X8RNK6Y2,TYH4E3FK,BRH3A8N3,8A4H687W,6HABG7NX,755AX332,FFS2P7PD,KCPB32CC,GAGMB2C8,S5NYTQH9,EETFLJD2,A4KHJ8GB,K34NPW42,FRX6MKDY,KSDEMR5S,T45TB597,VTYV3JKG,8K9D5FG6,X7ARHHAT,TE7SWCGA}'::TEXT[])
) AS v(group_word, codes)
JOIN t_user_group AS g ON g.word = v.group_word
CROSS JOIN LATERAL UNNEST(v.codes) AS assigned(code)
JOIN t_action AS a ON a.code = assigned.code
ORDER BY g.id, a.id;

-- Local seed credentials intentionally use the username as the password.
INSERT INTO t_user (role_id, username, code, status)
SELECT r.id, v.username, v.code, v.status
FROM (VALUES
    ('guest', 'guest', 'VWKNYWNF', 1),
    (NULL, 'readonly', 'SWS8MCD6', 1),
    (NULL, 'write', 'C4FL7VGG', 1),
    (NULL, 'nodelete', 'RSY34NYR', 1),
    ('admin', 'admin', 'RYQQFLEF', 1),
    ('developer', 'developer', 'PC787YK3', 1),
    ('operator', 'operator', 'GT8229RP', 1)
) AS v(role_word, username, code, status)
LEFT JOIN t_role AS r ON r.word = v.role_word;

INSERT INTO t_user_action_relation (user_id, action_id)
SELECT u.id, a.id
FROM (VALUES
    ('guest', '{B7RP4HYW,LKL6AL6T}'::TEXT[]),
    ('readonly', '{B7RP4HYW,LKL6AL6T}'::TEXT[]),
    ('write', '{B7RP4HYW,LKL6AL6T}'::TEXT[]),
    ('nodelete', '{B7RP4HYW,LKL6AL6T}'::TEXT[]),
    ('admin', '{B7RP4HYW,LKL6AL6T}'::TEXT[]),
    ('developer', '{B7RP4HYW,LKL6AL6T}'::TEXT[]),
    ('operator', '{B7RP4HYW,LKL6AL6T}'::TEXT[])
) AS v(username, codes)
JOIN t_user AS u ON u.username = v.username
CROSS JOIN LATERAL UNNEST(v.codes) AS assigned(code)
JOIN t_action AS a ON a.code = assigned.code
ORDER BY u.id, a.id;

INSERT INTO t_user_security (user_id, password_hash)
SELECT u.id, v.password_hash
FROM (VALUES
    ('guest', '$2a$10$DzWbkb12WHoyj5UPIAdHBOYXFi6jn5gzQRUoOU8c6oZ9XJx9w6Tju'),
    ('readonly', '$2a$10$e5bhTbZUo8JLBWOfxWY7A.BpiGCTgvV3PxIhPozM9UolwFuENjIZi'),
    ('write', '$2a$10$SB4cqKKE5t9ACvMXtHaJuOafN1nvJgdK.5XxVAITBCSsU.gSNTbAm'),
    ('nodelete', '$2a$10$.QZNNNrOuEdPvV0UdYwEae942Bb7Hr28Zb0vrbBRocHUkSpqk/Uqu'),
    ('admin', '$2a$10$30p0/2rXDEQMlENvObbsOOWEcQ/UtK7HwTnSph0OWg9YSXWWWADjm'),
    ('developer', '$2a$10$27TEL7BVoUIC1eBQaOsIueLPuoID2VA.2aIXAy4kcI5e3IaxwDIl.'),
    ('operator', '$2a$10$ibw1wSobR/4DJhrPPey6.ekHt/1XuPwzf16D.MUpWQQHHz9k/yGJe')
) AS v(username, password_hash)
JOIN t_user AS u ON u.username = v.username;

INSERT INTO t_user_user_group_relation (user_id, user_group_id)
SELECT u.id, g.id
FROM (VALUES
    ('readonly', 'readonly'),
    ('write', 'write'),
    ('nodelete', 'nodelete')
) AS v(username, group_word)
JOIN t_user AS u ON u.username = v.username
JOIN t_user_group AS g ON g.word = v.group_word;

{{ end -}}
-- A fresh schema has no messages; initialize zero-count statistics and broadcast version anchor.
INSERT INTO t_msg_broadcast_state (id, version) VALUES (1, 0);

INSERT INTO t_user_msg_status (user_id)
SELECT id
FROM t_user
ORDER BY id;

-- +migrate Down
-- Undo only the tables seeded above. DELETE avoids requiring every table
-- referencing t_user to participate in a TRUNCATE.
DELETE FROM t_user_msg_status;

DELETE FROM t_msg_broadcast_state;

DELETE FROM t_user_action_relation;

{{ if not .Computed.only_super_final -}}
DELETE FROM t_user_group_action_relation;

DELETE FROM t_user_user_group_relation;

{{ end -}}
DELETE FROM t_role_action_relation;

DELETE FROM t_user_security;

DELETE FROM t_user;

{{ if not .Computed.only_super_final -}}
DELETE FROM t_user_group;

{{ end -}}
DELETE FROM t_role;

{{ if not .Computed.only_super_final -}}
SELECT setval(pg_get_serial_sequence('t_user_group', 'id'), 1, FALSE);
{{ end -}}
SELECT setval(pg_get_serial_sequence('t_user', 'id'), 1, FALSE);
SELECT setval(pg_get_serial_sequence('t_role', 'id'), 1, FALSE);
