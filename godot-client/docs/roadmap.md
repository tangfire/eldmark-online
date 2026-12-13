# Eldmark: roadmap

Where the game is, the milestones in order, what closes each one and what comes next. The master list with every
item is [backlog.md](backlog.md); the design is [vision.md](vision.md) and the domain documents it points to.
Updated on 7 December 2026.

## Where we are

- **Phases 1 to 5 are in `main`**: character and camera, networking, action combat, the first capturable fort
  (Vado Gris) and accounts, characters and persistence through the Go platform.
- **The seven lanes of 6 and 7 November are in `main`** since 7 December 2026 (combat, interaction, wolf v2,
  maintenance, NPCs, progression and zones), with the fixes of their review: 93 commits and 652 files.
- **Current milestone: CV1, "Hondal: from Granvik to the Choice"** (phase 6). Its requirements stage is done and
  21 of its 116 items are closed; 95 are open.
- The whole backlog has 506 items, 355 of them open.

## Milestones

| # | Milestone | State | What closes it |
|---|---|---|---|
| M1 | First playable slice (phases 2 to 5) | Done in `main` | The network, sword-and-shield combat with rewind, the Vado Gris fort with its NPCs, abilities, chat and groups, and the platform service |
| M2 | CV1: Act I in Hondal (phase 6) | In progress: 21 of 116 items closed | The seven checkable criteria of the slice (below) |
| M3 | The first realm (rest of phase 6) | Planned | Isenholm, the zone 1-10, wall and gate, the fire staff and the Arcanist, notice boards, group quests, consumables, gathering, and the first professions with the bank |
| M4 | Full war zone (phase 7) | Planned | Eldrun (3 x 3 km) with several forts and castles, siege weapons, the Ember economy, the war map and the realm panel |
| M5 | The three realms and scaling (phase 8) | Planned | Solmarch and Askarra, dungeons, channels across several hosts, hardening and launch distribution |
| — | After launch | Planned | Seasons, mounts, wardrobe and controller support |

## CV1, the current milestone

A new Vardheim character, with the platform, plays Act I in Hondal with the NPCs of Granvik, fights four families
(wolves, deserters, the Hollow and cultists) at five points of interest, reaches level 10 in about 4 h, travels to
Isenholm, chooses a specialization after its trial and crosses to Vado Gris for the Baptism of fire.

| Stage | Items | Closed | Open | What it delivers |
|---|---|---|---|---|
| H0 | 1-4 | 4 | 0 | Requirements: the split of the zone server, the network format of the server messages (protocol 8) and localization L1b and L1c |
| CV1-a | 5-66 | 12 | 50 | Systems without content, in `test_world` and Vado Gris: progression, attributes, mastery, talents, loadout, mana, areas, projectiles, NPCs, interaction and dialogue |
| CV1-b | 67-86 | 4 | 16 | The zone kit, Hondal, the core of Isenholm and the handoffs between zones |
| CV1-c | 87-107 | 1 | 20 | The four weapons, the specializations and the T1 bestiary |
| CV1-d | 108-116 | 0 | 9 | Act I complete |

Open items of the slice by area: MUN 26, PRG 22, ART 14, UI 13, CMB 12, TEC 7, SOC 1.

It closes when all of this can be checked (backlog.md, "First vertical slice"):

1. The quest bot in `walk` mode completes m01-m13 from character creation, with the Hondal, Isenholm and Vado Gris handoffs, and the flow simulator gives level 10 at m10 ± 0.5 and about 4 h ± 10 %.
2. Ability slots 2 and 3 open at levels 3 and 6, the 4th ability with its mastery node and the ultimate on choosing a specialization; in Vado Gris everything works at effective level 60 and the War sheet matches the server.
3. The hatchet and the life staff stay inside their measured band, sustained healing is ≤ 117 HPS and the T1 TTKs are inside their envelope.
4. Loot falls personal and straight into the bag, is sold and repaired at the merchant, and gold and inventory match the server.
5. On reconnecting, level, attributes, masteries, talents, ability slots, specialization, the ultimate's cooldown, items and quests come back identical, and Go rejects the invalid fixtures.
6. With 48 bots and 200 NPCs in Hondal the tick p99 is ≤ 12 ms and the download ≤ 30 KB/s per client.
7. Captures in English and Spanish of Granvik, each point of interest, the offer and tracker of a quest, the talent tree, the specialization window, each ultimate, the merchant, a loot notice and the War sheet.

## What comes next, in order

The open items of the slice are taken in the order of its list (5 to 116), respecting each item's "Depends on". The
first ones:

| # | Item | State | Note |
|---|---|---|---|
| 5 | PRG-52 Content tables from CSV | In progress | The generator and its test exist for the level curve and the level rewards; the other tables get their CSV when their items land, and the CSV export of the structured `.tres` for balancing is missing |
| 7 | PRG-01 Stat sheet and shared formulas | In progress | The client's character window already shows the player's real maximum health; what remains needs PRG-17, PRG-55, PRG-06 and MUN-13 |
| 8 | PRG-17 Primary attributes | In progress | The rules, the stat sheet, the persistence and the `BUILD_REQUEST`/`BUILD_STATE` messages are in `main`; what remains is the passives of the thresholds and the combat wiring (CMB-31) |
| 9 | PRG-18 Weapon mastery | Open | Needs the rest of PRG-48 |
| 10 | PRG-19 Talent trees per weapon | Open | |
| 11 | PRG-47 Level rewards table and unlock notices | Open | |
| 12 | PRG-48 Build persistence: `progress_format` 2 | In progress | The attributes are persisted (format 2, S9, migration 0012); masteries, talents, picks, specialization and the messages 0x60-0x62 come with their catalogs |
| 13 | PRG-22 Experience sources and PvE curve | Open | |
| 14 | PRG-51 Progression data validator and leveling simulator | Open | |
| 15 | PRG-31 Power normalization in Eldrun and Vado Gris | Open | |
| 16 | UI-74 Attribute allocation | In progress | The character window spends and resets the points through `BUILD_REQUEST` and shows the server's answer; reassigning from level 20 (the RESPEC entry) and the localization of the window come later |

After the progression block come the combat systems of CV1-a (loadout, passives, mana, ultimate, allies, areas and
projectiles), the interaction and the dialogue, and the four stages of content.

## Parallel tracks

- **Localization (UI-04).** L1a, L1b, L1c and L4a are in `main`. The remaining increments (L2a to L8b: account
  screens, character screens, loading and rejections, combat HUD, hints and nameplates, server messages L4b to L4d,
  platform messages, moderation and operations) are each merged on their own, with captures in both languages.
- **Visual quality.** Waves 0 to 6 are delivered; what remains is in [quality.md](quality.md).
- **Engine.** Godot 4.7.2 today. The migration to Godot 4.8 with Terrain3D 1.1.0 is prepared in the branch
  `try/godot-4.8` (full suite green) and waits for 4.8 stable; Terrain3D 1.1.0 measures about 40 % fewer FPS in the
  review cameras, so its cost has to be understood before adopting it.
- **Release and CI.** The export presets and the test server (TEC-12, TEC-20) are in `main`; continuous integration
  runs the Godot suite in four shards, the Windows launcher job, the Go platform with its end-to-end tests, CodeQL
  and govulncheck.

## Decisions that wait for you

The four pending decisions of the backlog: **P1** whether the generated zone data stay out of git, **P2** whether
about 50 hours to level 60 is right, **P3** whether the story works, and **P4** where wolves, boars and bears come
from. Each one blocks a specific part of phase 6 (backlog.md, "Pending decisions").

## What this is for

Eldmark is a game, but the point of the repository is to be a reusable base for an MMORPG in Godot 4: an
authoritative server with client-side prediction and lag compensation, independent zones, a data-driven combat,
progression, inventory and persistence layer, and a Go platform with accounts, leases and saves. The content
(realms, zones, NPCs, quests, art, tables) is what another game would replace; the pieces above are what it would
keep. Every increment keeps that separation (shared, server and client never depend on each other) so the base
stays usable.

## Progress log (for the video log)

Every batch is committed and pushed to `main` with its captures in `Eldmark-capturas/<date>_<batch>/` (outside the
repository, next to it).

| Date | Batch | What can be shown |
|---|---|---|
| 2026-12-05 | CV1 batch 1: the seven lanes | NPC nameplates with level and rank, interaction and dialogue, the level-up notice with its unlocks, the zone captures, the wolves with their model |
| 2026-12-07 | Attributes and build persistence | The character window at level 25 with 48 attribute points (2 per level) and the real maximum health; the level 10 unlock notice; the wolves with their model; the bestiary gallery |
| 2026-12-07 | Spending attribute points (UI-74, protocol 9) | The character window with the five attributes, the free points and `−`/`+`, "Aplicar" and "Reiniciar"; six points spent through the window and the server's answer |

## How the work is picked

1. From the current milestone, in the order of its list, respecting "Depends on".
2. Each item closes with its tests; the full suite runs headless in four shards (about 12 minutes).
3. The work is merged into `main` in small increments, and the "Where we are" section of the backlog is updated
   with each batch.
