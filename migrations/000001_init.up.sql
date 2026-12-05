-- The walking-skeleton migration establishes the migration runner and a small
-- piece of durable state that proves the schema is usable. Domain tables land in
-- later slices.
CREATE TABLE service_metadata (
    key        TEXT PRIMARY KEY,
    value      TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

INSERT INTO service_metadata (key, value) VALUES ('service', 'paysplit-api');
