class_name WeaponBand
extends Resource
## One row of [WeaponBalanceBands] (docs/weapons.md, section 3.1).

## Band name, the value of [member WeaponDefinition.balance_band].
@export var id: StringName
## Allowed DPS of the light combo against the dummy.
@export var light_dps_min: float = 0.0
@export var light_dps_max: float = 0.0
## Highest DPS of the heavy attack at full charge.
@export var heavy_dps_max: float = 0.0
## Highest share of the light DPS that the three base abilities may add (0.25 = 25 %).
@export var abilities_share_max: float = 0.25
## Free text for the sheet ("block 1.0", "no block", ...).
@export var note: String = ""
