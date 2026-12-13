class_name ZonePaintBuilder
extends RefCounted
## Terrain paint of a [ZoneLayout] (MUN-14): which texture is under each meter and the color map.
## Rules, from the strongest: water and its banks, roads, steep ground (rock), areas, and the base
## grass broken up by noise. They use the arrays of [ZoneHeightField], so the paint follows the same
## rivers and roads as the ground.

var _field: ZoneHeightField
var _noise: FastNoiseLite


func _init(field: ZoneHeightField) -> void:
	_field = field
	_noise = FastNoiseLite.new()
	_noise.seed = field.layout.rng_seed + 77
	_noise.frequency = 0.035
	_noise.fractal_octaves = 2


## For [method ZoneTerrainBuilder.build_control]: (base, overlay, blend 0 to 255).
func paint(x: float, z: float, _height: float, slope: float) -> Vector3i:
	var idx: int = _field.index_of(x, z)
	var n: float = _noise.get_noise_2d(x, z)
	var base: int = ZoneTerrainBuilder.T_GRASS
	var overlay: int = ZoneTerrainBuilder.T_DRY
	var blend: float = clampf(0.4 + n * 1.2, 0.0, 1.0)
	var area: int = _field.area_index[idx]
	if area != 255:
		var def: LayoutArea = _field.layout.areas[area]
		overlay = def.ground
		blend = clampf(def.density + n * 0.4, 0.0, 1.0)
	var steep: float = smoothstep(22.0, 38.0, slope)
	if steep > 0.02:
		overlay = base if blend < 0.5 else overlay
		base = ZoneTerrainBuilder.T_ROCK
		blend = (1.0 - steep) * (1.0 - 0.4 * absf(n))
	var road: float = _field.road_edge[idx]
	if road < 2.0:
		var on_road: float = 1.0 - smoothstep(0.0, 2.0, road)
		overlay = base
		base = ZoneTerrainBuilder.T_DIRT
		blend = (1.0 - on_road) * 0.9 + clampf(n * 0.2, 0.0, 0.15) * on_road
		if road < -0.5 and absf(n) > 0.35:
			overlay = ZoneTerrainBuilder.T_GRAVEL
			blend = 0.6
	var water: float = _field.river_edge[idx]
	if water < 5.0:
		if water < 0.5:
			base = ZoneTerrainBuilder.T_BED
			overlay = ZoneTerrainBuilder.T_MUD
			blend = clampf(0.3 + n, 0.0, 1.0)
		else:
			var bank: float = smoothstep(0.5, 5.0, water)
			overlay = base
			base = ZoneTerrainBuilder.T_MUD
			blend = bank
	return Vector3i(base, overlay, int(roundf(blend * 255.0)))


## For [method ZoneTerrainBuilder.build_color]: tint of the ground (alpha is the roughness).
func color_at(x: float, z: float, h: float) -> Color:
	var large: float = _noise.get_noise_2d(x * 0.3, z * 0.3)
	var small: float = _noise.get_noise_2d(x * 1.7 + 13.0, z * 1.7 - 7.0)
	var bright: float = 0.92 + large * 0.16 + small * 0.06
	var tint: Color = Color(1.0, 1.0, 1.0)
	var dry: float = smoothstep(0.05, 0.45, _noise.get_noise_2d(x * 0.6 - 40.0, z * 0.6 + 25.0))
	tint = tint.lerp(Color(1.08, 1.0, 0.82), dry * 0.6)
	var wet: float = 1.0 - smoothstep(0.0, 16.0, _field.river_edge[_field.index_of(x, z)])
	tint = tint.lerp(Color(0.86, 0.95, 0.88), wet * 0.7)
	tint = tint.lerp(Color(0.95, 0.97, 1.02), smoothstep(40.0, 90.0, h))
	return Color(clampf(bright * tint.r, 0.0, 1.0), clampf(bright * tint.g, 0.0, 1.0),
			clampf(bright * tint.b, 0.0, 1.0), 0.5)
