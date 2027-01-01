-- reason_code: why a release found was rejected or left out, as a stable
-- English word (scoring.Decision.RejectCode, search.Code) next to the
-- Italian sentence in reason, so that the pages tell the cases apart
-- without reading the sentence. '' for an accepted release, and for the
-- rows saved before this migration, until the next search of their item
-- replaces them.
ALTER TABLE found_releases ADD COLUMN reason_code TEXT NOT NULL DEFAULT '';

-- Once, for the rows saved before: the two cases the pages recognised from
-- the sentence until now keep being recognised, from the code. A release
-- left out only for a namesake (K3)...
UPDATE found_releases SET reason_code = 'namesake'
WHERE status = 'filtered' AND reason GLOB 'nome senza anno, può essere *';

-- ...and a complete series left out of a search (deviation 13), which the
-- page offers to take whole: for an episode, without the season searched,
-- with a season not asked for or already taken.
UPDATE found_releases SET reason_code = 'pack_episode'
WHERE status = 'filtered' AND reason GLOB 'serie completa · *: si cerca S[0-9]*E[0-9]*';
UPDATE found_releases SET reason_code = 'pack_other_season'
WHERE status = 'filtered' AND reason GLOB 'serie completa · *: si cerca la stagione [0-9]*';
UPDATE found_releases SET reason_code = 'pack_taken'
WHERE status = 'filtered' AND reason GLOB 'serie completa · *: la stagione [0-9]* non è nella richiesta o ha già qualcosa';

-- Then, once, every other row saved before whose sentence gives one code
-- for certain (message 431): the sentences of search (filtered) and of
-- scoring (rejected) of today, each with its status. A sentence that gives
-- more than one code stays without one (grey on the page): a score below
-- the minimum is score_non_ita only with the weight of non-ITA in it
-- (-10000, or -9900 with ITA by the untaggedOriginalLanguage rule), never
-- score (the sentence does not say whether non-ITA was among the formats).
-- The sentences live here only, never in the code that stays.
UPDATE found_releases SET reason_code = CASE
  WHEN reason GLOB 'categoria * (*), si cerca *' THEN 'category'
  WHEN reason = 'dimensione sconosciuta (0 MiB)' THEN 'size_unknown'
  WHEN reason GLOB 'dimensione *, sotto i 50 MiB' THEN 'size_small'
  WHEN reason GLOB 'nessun nome cercato nel nome (titolo letto *)' THEN 'other_title'
  WHEN reason GLOB 'pacchetto di più stagioni (*): non supportato' THEN 'pack_unsupported'
  WHEN reason GLOB 'serie completa (*): TMDB non ha *' THEN 'pack_unknown_season'
  WHEN reason GLOB 'anno [0-9]* nel nome, la serie è del *' THEN 'year_outside'
  WHEN reason = 'non indica stagione ed episodio' THEN 'no_episode'
  WHEN reason GLOB 'contiene *, TMDB ne ha [0-9]*' THEN 'unknown_episode'
  WHEN reason GLOB 'pacchetto parziale ([0-9]* di * episodi)' THEN 'partial_pack'
  WHEN reason GLOB 'pacchetto della stagione 0: si cerca la puntata S00E[0-9]*' THEN 'season0_pack'
  WHEN reason GLOB 'non indica la stagione 0 (cercato S00E[0-9]*)' THEN 'season0_untagged'
  WHEN reason GLOB 'contiene *, cercato *' THEN 'wrong_episode'
  WHEN reason GLOB 'è una serie con più stagioni (*), si cerca un film'
    OR reason GLOB 'è una puntata di una serie (episodi *), si cerca un film'
    OR reason GLOB 'è una serie (stagione [0-9]*), si cerca un film' THEN 'movie_is_show'
  WHEN reason GLOB 'anno [0-9]*, cercato [0-9]* (±1)' THEN 'year_off'
  WHEN reason GLOB 'anno mancante e titolo letto * non esatto' THEN 'no_year_loose'
  WHEN reason GLOB 'anno mancante e dimensione * sotto i 600 MiB' THEN 'no_year_small'
  WHEN reason = 'anno mancante nel nome (ALLOW_NO_YEAR=false)' THEN 'no_year_off'
  ELSE '' END
WHERE status = 'filtered' AND reason_code = '';

UPDATE found_releases SET reason_code = CASE
  WHEN reason = 'già scartata in precedenza' THEN 'excluded'
  WHEN reason GLOB 'punteggio -[0-9]* sotto il minimo *' AND score <= -9900 THEN 'score_non_ita'
  WHEN reason GLOB 'qualità * non ammessa' THEN 'quality'
  WHEN reason GLOB 'audio * (doppiaggio in sala)' THEN 'dubbing'
  WHEN reason GLOB '[0-9]* seeder, minimo [0-9]*' THEN 'seeders'
  WHEN reason = 'risoluzione non ammessa (SD/sconosciuta)' THEN 'resolution'
  WHEN reason IN ('sorgente CAM non ammessa', 'sorgente TELESYNC non ammessa', 'sorgente TELECINE non ammessa', 'sorgente SCREENER non ammessa') THEN 'source_pirated'
  WHEN reason IN ('sorgente Unknown non ammessa', 'sorgente DVD non ammessa', 'sorgente HDTV non ammessa', 'sorgente WEBRip non ammessa', 'sorgente WEBDL non ammessa', 'sorgente Bluray non ammessa', 'sorgente Remux non ammessa') THEN 'source'
  WHEN reason GLOB 'Remux di * GiB oltre il tetto di [0-9]* GiB'
    OR reason = 'Remux di dimensione sconosciuta: impossibile verificare il tetto' THEN 'remux_size'
  ELSE '' END
WHERE status = 'rejected' AND reason_code = '';
