-- Synchronization of the WeCom departments into the visitor user groups.
-- wecom_dept_syncs: one row per knowledge base that ever switched it on (no
-- row: off), with the outcome of the last round. wecom_dept_groups: the
-- user group (auth_groups) of each department, and since when a department
-- is gone (disabled_at). The groups and their members stay in auth_groups.
-- There are no versions 45 to 47, and none may be added: only versions above
-- the one a database is at are run, so a database already at 48 would never
-- get them. A new migration takes a number above the highest one.
CREATE TABLE IF NOT EXISTS wecom_dept_syncs (
    kb_id           text        NOT NULL,
    enabled         boolean     NOT NULL DEFAULT false,
    run_id          text        NOT NULL DEFAULT '',
    status          text        NOT NULL DEFAULT '',
    reason          text        NOT NULL DEFAULT '',
    trigger_type    text        NOT NULL DEFAULT '',
    started_at      timestamptz NULL,
    finished_at     timestamptz NULL,
    last_success_at timestamptz NULL,
    departments     integer     NOT NULL DEFAULT 0,
    members         integer     NOT NULL DEFAULT 0,
    result          jsonb       NULL,
    pending         jsonb       NULL,
    updated_by      text        NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT wecom_dept_syncs_pkey PRIMARY KEY (kb_id)
);

CREATE INDEX IF NOT EXISTS idx_wecom_dept_syncs_enabled ON wecom_dept_syncs (enabled);

CREATE TABLE IF NOT EXISTS wecom_dept_groups (
    kb_id         text        NOT NULL,
    department_id bigint      NOT NULL,
    auth_group_id integer     NOT NULL,
    disabled_at   timestamptz NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT wecom_dept_groups_pkey PRIMARY KEY (kb_id, department_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS uniq_wecom_dept_groups_auth_group_id ON wecom_dept_groups (auth_group_id);
