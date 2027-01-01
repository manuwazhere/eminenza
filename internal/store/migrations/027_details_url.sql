-- details_url: the page of a release on its indexer (indexer.DetailsURL),
-- for the link of «Release trovate». NULL for the rows saved before this
-- migration, until the next search of their item replaces them; '' for a
-- release with no page.
ALTER TABLE found_releases ADD COLUMN details_url TEXT;
