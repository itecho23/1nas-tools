-- Task engine and instance tables for the deployment runtime.
CREATE TABLE IF NOT EXISTS tasks (
    seq             INTEGER PRIMARY KEY AUTOINCREMENT,
    id              TEXT NOT NULL UNIQUE,
    type            TEXT NOT NULL,
    target_type     TEXT NOT NULL DEFAULT '',
    target_id       TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL,
    step            TEXT NOT NULL DEFAULT '',
    progress        INTEGER NOT NULL DEFAULT 0,
    error_code      TEXT NOT NULL DEFAULT '',
    error_message   TEXT NOT NULL DEFAULT '',
    payload_json    TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT NOT NULL DEFAULT '',
    created_at      TEXT NOT NULL,
    started_at      TEXT NOT NULL DEFAULT '',
    finished_at     TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_tasks_status_created ON tasks(status, created_at);
CREATE INDEX IF NOT EXISTS idx_tasks_target ON tasks(target_type, target_id);
CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_idempotency ON tasks(idempotency_key) WHERE idempotency_key <> '';

CREATE TABLE IF NOT EXISTS task_steps (
    task_id     TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    step        TEXT NOT NULL,
    seq         INTEGER NOT NULL,
    state       TEXT NOT NULL,
    started_at  TEXT NOT NULL DEFAULT '',
    finished_at TEXT NOT NULL DEFAULT '',
    detail      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (task_id, step)
);

CREATE TABLE IF NOT EXISTS task_logs (
    id      INTEGER PRIMARY KEY AUTOINCREMENT,
    task_id TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
    ts      TEXT NOT NULL,
    level   TEXT NOT NULL DEFAULT 'info',
    line    TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_task_logs_task ON task_logs(task_id, id);

CREATE TABLE IF NOT EXISTS instances (
    seq              INTEGER PRIMARY KEY AUTOINCREMENT,
    id               TEXT NOT NULL UNIQUE,
    app_id           TEXT NOT NULL,
    template_version TEXT NOT NULL DEFAULT '',
    name             TEXT NOT NULL UNIQUE,
    suite_id         TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL,
    desired_json     TEXT NOT NULL DEFAULT '',
    compose_dir      TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    updated_at       TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_instances_app ON instances(app_id);
CREATE INDEX IF NOT EXISTS idx_instances_status ON instances(status);

CREATE TABLE IF NOT EXISTS instance_ports (
    instance_id    TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    name           TEXT NOT NULL,
    host_port      INTEGER NOT NULL,
    container_port INTEGER NOT NULL,
    protocol       TEXT NOT NULL DEFAULT 'tcp',
    bind_ip        TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (instance_id, name)
);

CREATE TABLE IF NOT EXISTS instance_mounts (
    instance_id    TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    role           TEXT NOT NULL,
    host_path      TEXT NOT NULL DEFAULT '',
    target         TEXT NOT NULL,
    mode           TEXT NOT NULL DEFAULT 'rw',
    hardlink_group TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (instance_id, role)
);

CREATE TABLE IF NOT EXISTS secrets (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    instance_id TEXT NOT NULL REFERENCES instances(id) ON DELETE CASCADE,
    key         TEXT NOT NULL,
    value_enc   TEXT NOT NULL,
    created_at  TEXT NOT NULL,
    UNIQUE (instance_id, key)
);
