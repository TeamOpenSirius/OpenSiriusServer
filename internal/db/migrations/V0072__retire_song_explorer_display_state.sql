-- Remove only derived state for the retired server-side Song Explorer UI.
-- Game scores, source coverage and administrative correction boundaries remain authoritative.
DROP TRIGGER IF EXISTS song_chart_distribution_revision ON song_chart_progress;
DROP TRIGGER IF EXISTS song_star_distribution_revision ON sp_rate_states;
DROP FUNCTION IF EXISTS bump_song_chart_revision();
DROP TABLE IF EXISTS song_chart_revisions;
DROP TABLE IF EXISTS song_chart_statistics;
DROP TABLE IF EXISTS song_explorer_snapshots;
