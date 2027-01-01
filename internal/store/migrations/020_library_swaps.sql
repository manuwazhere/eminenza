-- The journal of a swap of library files (D36): a file already in the
-- library is replaced by a new one with a hidden temporary file and a rename.
-- The rows exist only while a swap runs; the monitor reads them to go back
-- (state placing) or forward (state committed) after an interrupted run.
CREATE TABLE library_swaps (
    id         INTEGER PRIMARY KEY,
    request_id INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    new_grab_id INTEGER NOT NULL UNIQUE,
    state      TEXT    NOT NULL CHECK (state IN ('placing', 'committed')),
    created_at INTEGER NOT NULL
);
CREATE INDEX library_swaps_by_request ON library_swaps (request_id);

-- One row per new file: the columns of imports it will become, plus the
-- temporary path and the device and inode of the temporary file (written at
-- commit; recovery compares files by them, never by name).
CREATE TABLE library_swap_files (
    id       INTEGER PRIMARY KEY,
    swap_id  INTEGER NOT NULL REFERENCES library_swaps (id) ON DELETE CASCADE,
    temp     TEXT    NOT NULL,
    dest     TEXT    NOT NULL,
    source   TEXT    NOT NULL,
    method   TEXT    NOT NULL,
    size     INTEGER NOT NULL DEFAULT 0,
    season   INTEGER NOT NULL,
    episode  INTEGER NOT NULL,
    subtitle INTEGER NOT NULL DEFAULT 0,
    dev      INTEGER NOT NULL DEFAULT 0,
    ino      INTEGER NOT NULL DEFAULT 0,
    UNIQUE (swap_id, dest)
);

-- The old library files to remove after the swap: the old dests minus every
-- new dest, already reduced when written.
CREATE TABLE library_swap_old (
    swap_id INTEGER NOT NULL REFERENCES library_swaps (id) ON DELETE CASCADE,
    dest    TEXT    NOT NULL,
    PRIMARY KEY (swap_id, dest)
);

-- The replacement of imported grabs that was CONFIRMED (written by Adopt
-- with the new grab): for each old grab it says which library files the
-- person saw going away. A retry of a failed swap redoes it only if the old
-- grabs and their files are still exactly these; otherwise a new
-- confirmation is asked. Removed when the swap commits.
CREATE TABLE library_replacements (
    request_id  INTEGER NOT NULL REFERENCES requests (id) ON DELETE CASCADE,
    new_grab_id INTEGER NOT NULL,
    old_grab_id INTEGER NOT NULL,
    dest        TEXT    NOT NULL,
    PRIMARY KEY (new_grab_id, old_grab_id, dest)
);
CREATE INDEX library_replacements_by_request ON library_replacements (request_id);
