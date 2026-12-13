-- irreversible
-- Level cap 60 (advancement.md §1, PRG-46): the level column accepts 1-60 and every character gets the level its XP
-- gives on the new curve (levels move in both directions: they are test data from the cap-40 curve).

alter table character_progress drop constraint character_progress_level_check;

-- Thresholds of data/progression/level_curve.tres (total XP to reach each level), generated from levels.csv.
update character_progress cp
set level = coalesce((
  select max(t.level)
  from (values
    (1, 0), (2, 800), (3, 2620), (4, 5020), (5, 7970), (6, 11470), (7, 15520), (8, 20130), (9, 25310), (10, 31080),
    (11, 37450), (12, 44430), (13, 52030), (14, 60270), (15, 69160), (16, 78710), (17, 88940), (18, 99860),
    (19, 111480), (20, 123820), (21, 136880), (22, 150680), (23, 165240), (24, 180560), (25, 196650),
    (26, 213530), (27, 231210), (28, 249690), (29, 268990), (30, 289120), (31, 310090), (32, 331910),
    (33, 354590), (34, 378140), (35, 402580), (36, 427910), (37, 454140), (38, 481280), (39, 509340),
    (40, 538330), (41, 568260), (42, 599140), (43, 630980), (44, 663780), (45, 697560), (46, 732330),
    (47, 768090), (48, 804850), (49, 842630), (50, 881430), (51, 921260), (52, 962120), (53, 1004030),
    (54, 1046990), (55, 1091010), (56, 1136110), (57, 1182280), (58, 1229540), (59, 1277900), (60, 1327360)
  ) as t(level, total)
  where t.total <= cp.xp_total), 1);

-- XP above the new cap total is brought to it (invariant I8).
update character_progress set xp_total = 1327360 where xp_total > 1327360;

alter table character_progress add constraint character_progress_level_check check (level between 1 and 60);
