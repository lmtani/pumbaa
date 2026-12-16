-- +goose Up
-- What a machine type is made of. A type's shape never changes, so a row is
-- read from the provider once and kept.
CREATE TABLE IF NOT EXISTS machine_types (
    name       TEXT PRIMARY KEY,
    cpus       INTEGER NOT NULL,
    memory_mb  INTEGER NOT NULL,
    gpu_type   TEXT NOT NULL DEFAULT '',
    gpu_count  INTEGER NOT NULL DEFAULT 0,
    fetched_at TEXT NOT NULL
);

-- The provider's list prices, per hour of one unit: a core, a GiB of memory,
-- an accelerator. The whole table is replaced at each sync.
CREATE TABLE IF NOT EXISTS rates (
    resource     TEXT NOT NULL,
    product      TEXT NOT NULL,
    region       TEXT NOT NULL,
    spot         INTEGER NOT NULL,
    usd_per_hour REAL NOT NULL,
    sku          TEXT NOT NULL,
    PRIMARY KEY (resource, product, region, spot)
);

-- When the rates were last read from the provider: a single row.
CREATE TABLE IF NOT EXISTS rate_sync (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    fetched_at TEXT NOT NULL
);
