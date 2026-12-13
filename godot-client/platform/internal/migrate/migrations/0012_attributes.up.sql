-- Attributes (advancement.md §5 and §13.3, PRG-17 and PRG-48): the points spent in each one, which the zone
-- carries in the record (progress_format 2). The masteries, talents, loadouts, specialization and veteran counters
-- arrive with their catalogs (PRG-18, PRG-19, PRG-49) in the migrations that follow.

alter table character_progress
  add column attr_str smallint not null default 0 check (attr_str between 0 and 118),
  add column attr_dex smallint not null default 0 check (attr_dex between 0 and 118),
  add column attr_int smallint not null default 0 check (attr_int between 0 and 118),
  add column attr_foc smallint not null default 0 check (attr_foc between 0 and 118),
  add column attr_con smallint not null default 0 check (attr_con between 0 and 118);
