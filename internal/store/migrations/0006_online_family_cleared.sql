-- A profile's tombstone against the Family's writes of one movie or
-- episode: cleared_at is when the profile went back to its own place there
-- (RestoreOwn) and the row a Family's watching carried to it was taken
-- away. A Family's report as of that time or older that arrives later is
-- not carried to the profile again; the profile's own writes, and the
-- Family's newer ones, are not refused.
CREATE TABLE online_family_cleared (
  user_uid TEXT NOT NULL,
  kind TEXT NOT NULL,
  tmdb_id INTEGER NOT NULL,
  season INTEGER NOT NULL DEFAULT 0,
  episode INTEGER NOT NULL DEFAULT 0,
  cleared_at TEXT NOT NULL,
  PRIMARY KEY(user_uid, kind, tmdb_id, season, episode)
);
