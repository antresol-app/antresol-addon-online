-- The Family (a shared profile of several people) carries places into
-- progress; the addon keeps what each profile watched by itself apart.
--   via_family  the uid of the Family that wrote the row ('' for a
--               profile's own watching); the reads for a Family take only
--               rows with via_family = '';
--   online_progress_own       a profile's own position of an episode (the
--               same columns as the row it keeps, none of its snapshot):
--               written by the profile's own watching only, never by a
--               Family's record; an old own record does not delete it, the
--               own finish does;
--   online_progress_own_last  the profile's latest own episode of a title
--               (the one online_progress_own is read by).
-- The addon has no users table, so no foreign keys here either.
ALTER TABLE online_progress ADD COLUMN via_family TEXT NOT NULL DEFAULT '';

CREATE TABLE online_progress_own (
  user_uid TEXT NOT NULL,
  kind TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL,
  season INTEGER NOT NULL DEFAULT 0,
  episode INTEGER NOT NULL DEFAULT 0,
  position_ms INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  finished INTEGER NOT NULL DEFAULT 0,
  source TEXT NOT NULL DEFAULT '',
  voice TEXT NOT NULL DEFAULT '',
  quality TEXT NOT NULL DEFAULT '',
  updated_at TEXT NOT NULL,
  PRIMARY KEY(user_uid, kind, tmdb_id, season, episode)
);

CREATE TABLE online_progress_own_last (
  user_uid TEXT NOT NULL,
  kind TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL,
  season INTEGER NOT NULL DEFAULT 0,
  episode INTEGER NOT NULL DEFAULT 0,
  updated_at TEXT NOT NULL,
  PRIMARY KEY(user_uid, kind, tmdb_id)
);
