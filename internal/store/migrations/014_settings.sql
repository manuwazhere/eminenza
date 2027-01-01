-- The settings the person changed from the app (eminenza settings; later
-- the Settings page): a value here wins over the environment, which gives
-- the defaults. key is the name of the variable (SEED_RATIO_MIN...), value
-- its text as in the environment; the app checks it. updated_at in Unix
-- seconds.
CREATE TABLE settings (
    key        TEXT    PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
);
