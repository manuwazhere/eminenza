-- leechers: the leechers of a release as its indexer gave them
-- (indexer.Release.Leechers), for «Release trovate» (message 483). NULL when
-- the indexer did not give them, and for the rows saved before this
-- migration until the next search of their item replaces them.
ALTER TABLE found_releases ADD COLUMN leechers INTEGER;
