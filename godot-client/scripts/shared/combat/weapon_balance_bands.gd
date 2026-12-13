class_name WeaponBalanceBands
extends Resource
## The role bands of docs/weapons.md, section 3.1, as data (CMB-43): one row per band, read by the
## validator (CMB-44) and the generated weapon sheet. The numbers are relative to the reference
## character (level 60, reference armor, power 1.0). Tools and tests only: nothing here is predicted.

## One row per band, in table order.
@export var bands: Array[WeaponBand] = []
## Control seconds allowed per 20 s of the base kit (stun and knockdown count 1, root 0.5).
@export var control_budget_s: float = 2.5
## Window (s) over which that budget is counted.
@export var control_window_s: float = 20.0
## Maximum damage in 3 s against a still dummy with lights and the three base abilities.
@export var burst_cap_3s: float = 500.0
## Largest radius (m) and target count per hit or pulse of a weapon area.
@export var area_radius_cap_m: float = 6.0
@export var area_targets_cap: int = 8
## Sustained healing cap on one ally (0.75 x the reference 156.3 DPS).
@export var healing_hps_cap: float = 117.0
## Shortest cooldown (s) of an active and of an ultimate.
@export var min_cooldown_s: float = 6.0
@export var min_ultimate_cooldown_s: float = 120.0


## The band called [param band_id], or null.
func band(band_id: StringName) -> WeaponBand:
	for row: WeaponBand in bands:
		if row != null and row.id == band_id:
			return row
	return null
