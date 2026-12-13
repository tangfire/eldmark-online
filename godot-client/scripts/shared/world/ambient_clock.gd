class_name AmbientClock
extends RefCounted
## The fixed day of the ambient NPCs until the world clock arrives (MUN-27, docs/npcs.md section 7.2): one game day lasts two
## real hours, so a game minute is five real seconds. The clock is a pure function of the server tick, so the server and every
## client agree on the hour without sending it.
## [br][br]
## Shared; no clock of its own, no randomness.

const MINUTES_PER_DAY: int = 1440
## Ticks of a whole game day (2 h at 60 ticks per second) and of one game minute.
const DAY_TICKS: int = 2 * 3600 * 60
const MINUTE_TICKS: int = DAY_TICKS / MINUTES_PER_DAY
## The game day starts at this minute when the tick is 0 (07:00), so a fresh zone begins in the morning.
const START_MINUTE: int = 7 * 60


## The minute of the day (0 to 1439) at [param tick].
static func minute_of_day(tick: int) -> int:
	return (START_MINUTE + tick / MINUTE_TICKS) % MINUTES_PER_DAY
