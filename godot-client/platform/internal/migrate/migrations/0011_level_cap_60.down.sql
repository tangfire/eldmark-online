-- The levels and XP of the cap-60 curve cannot be mapped back onto the cap-40 one: staging and production restore the backup.
do $$ begin raise exception 'irreversible'; end $$;
