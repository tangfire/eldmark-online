class_name WeaponDefinition
extends Resource
## An equippable weapon (docs/combat.md, section 2): its attacks, block, dodge and
## abilities (docs/abilities.md, section 2.1).

## Unique weapon identifier (the catalog assigns it a u16 ID in alphabetical order).
@export var id: StringName
## Light attack combo, in order (1 to 3 hits).
@export var light_combo: Array[AttackDefinition] = []
## Heavy attack (charged by holding the attack button).
@export var heavy_attack: AttackDefinition
## Total frontal cone of the block (degrees; server only).
@export var block_angle_deg: float = 120.0
## Fraction of frontal physical damage that the block stops (1.0 = all; server only).
@export var block_mitigation: float = 1.0
## Fraction of the run speed allowed while blocking.
@export var block_move_scale: float = 0.5
## Turn toward the camera (rad/s) while blocking.
@export var block_turn_rate: float = 8.0
## Stamina that each point of absorbed damage costs (server only).
@export var block_stamina_per_damage: float = 1.0
## The weapon's dodge.
@export var dodge: DodgeDefinition
## Abilities (0-3); the position is the slot (ABILITY_1-3).
@export var abilities: Array[AbilityDefinition] = []
## false: the weapon does not block (the bow); BLOCK does nothing.
@export var can_block: bool = true

# --- Catalog v2 (CMB-43, docs/weapons.md, sections 2 and 5.2) ---------------------------------

## Role bits of [member roles] (tools: the generated sheet and the validator).
enum Role { TANK = 1, MELEE = 2, RANGED = 4, MAGIC = 8, HEALER = 16, SUPPORT = 32, CONTROL = 64 }
## Tag bits of [member tags] (server only: what the passives and ranks of a specialization point at).
enum Tag {
	MELEE = 1, RANGED = 2, MAGIC = 4, SHIELD = 8, ONE_HANDED = 16, TWO_HANDED = 32, STAFF = 64,
	POLEARM = 128, ELEMENTAL = 256, HEALING = 512, THROWN = 1024, SIEGE = 2048, SKIRMISH = 4096,
}
## Attribute indices (docs/advancement.md: str, dex, int, foc, con). CON is never a weapon attribute.
enum Attribute { NONE = -1, STR = 0, DEX = 1, INT = 2, FOC = 3, CON = 4 }

## Role bits ([enum Role]).
@export_flags("Tank:1", "Melee:2", "Ranged:4", "Magic:8", "Healer:16", "Support:32", "Crowd control:64") var roles: int = 0
## Tag bits ([enum Tag]).
@export_flags("Melee:1", "Ranged:2", "Magic:4", "Shield:8", "One handed:16", "Two handed:32",
		"Staff:64", "Polearm:128", "Elemental:256", "Healing:512", "Thrown:1024", "Siege:2048",
		"Skirmish:4096") var tags: int = 0
## Row of [WeaponBalanceBands] this weapon is measured against (empty = none).
@export var balance_band: StringName = &""
## true: its heavies and abilities spend mana (predicted).
@export var uses_mana: bool = false
## Attribute the damage scales with (weight 1.0) and the secondary one (weight [member secondary_weight]).
@export var primary_attribute: int = Attribute.NONE
@export var secondary_attribute: int = Attribute.NONE
@export var secondary_weight: float = 0.5
## The five actives and their variants (at most 15; the index is what travels). Predicted. Empty while the
## weapon still uses the fixed [member abilities] slots.
@export var ability_pool: Array[AbilityDefinition] = []
## Pool indices of the default bar (three), or empty. Predicted.
@export var default_picks: PackedInt32Array = PackedInt32Array()
## Fraction of magic damage the block stops (server only).
@export var block_magic_mitigation: float = 0.3
## Damage multiplier from behind (server only).
@export var backstab_multiplier: float = 1.5
