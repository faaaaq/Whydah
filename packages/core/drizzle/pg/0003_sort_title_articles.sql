-- Titles beginning with an article sort under the following word (The/A/An).
UPDATE library_items
SET sort_title = LOWER(TRIM(
  CASE
    WHEN LOWER(sort_title) LIKE 'the %' THEN SUBSTR(sort_title, 5)
    WHEN LOWER(sort_title) LIKE 'an %' THEN SUBSTR(sort_title, 4)
    WHEN LOWER(sort_title) LIKE 'a %' THEN SUBSTR(sort_title, 3)
    ELSE sort_title
  END
));
