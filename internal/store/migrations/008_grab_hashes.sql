-- Every hash a torrent is known by, besides grabs.info_hash (the primary one:
-- v1, or v2 cut to 40 digits). A hybrid torrent has a v1 and a v2 hash and
-- qBittorrent may list it under either; the app recognises it by any of them.
-- Space separated, lower case.
ALTER TABLE grabs ADD COLUMN extra_hashes TEXT NOT NULL DEFAULT '';
