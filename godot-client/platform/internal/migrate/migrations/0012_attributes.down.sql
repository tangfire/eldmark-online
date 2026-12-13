-- The split is not stored anywhere else: a character that goes back to the previous schema loses it (test data).
alter table character_progress
  drop column attr_str,
  drop column attr_dex,
  drop column attr_int,
  drop column attr_foc,
  drop column attr_con;
