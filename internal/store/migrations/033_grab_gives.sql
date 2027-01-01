-- grabs.gives: the episodes of its season the files of the torrent have, read
-- from their names as soon as they are known and before they are downloaded
-- ("1-5,7"; message 550, 4). Empty when they are not known, or when one of the
-- files does not say what it is: then the title of the release counts, as
-- before. The rows of before: empty.
ALTER TABLE grabs ADD COLUMN gives TEXT NOT NULL DEFAULT '';
