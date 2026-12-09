-- Movies were incorrectly given TV episode rows from TMDB's shared numeric id
-- namespace. Remove them; movie file counts and missing state use media_files.
UPDATE media_files SET episode_id = NULL
WHERE item_id IN (SELECT id FROM library_items WHERE kind = 'movie');

DELETE FROM episodes
WHERE item_id IN (SELECT id FROM library_items WHERE kind = 'movie');

DELETE FROM seasons
WHERE item_id IN (SELECT id FROM library_items WHERE kind = 'movie');
