class_name ZoneTerrainBuilder
extends RefCounted
## Terrain3D steps shared by every zone (MUN-14): height map, control map (paint), color map,
## the Terrain3D node itself and the region files.
##
## The zone decides what is under each meter (a height function and a paint function); this class
## turns that into images, a configured node and region data. The Vado Gris generator and
## [ZoneBuilder] both go through it, so a zone built by either has the same terrain settings.

## Texture slots of the shared terrain set: [file, name, uv_scale, albedo tint]. The uv_scale is the
## inverse of the side of the tile in meters. Same set for every realm: realms differ in the paint and
## the color map, not in the textures.
const TEXTURES: Array[Array] = [
	["grass_ground", "Hierba", 0.3, Color(0.84, 1.08, 0.76)],
	["grass_ground", "Hierba seca", 0.27, Color(1.06, 1.02, 0.84)],
	["dirt_floor", "Tierra", 0.34, Color(0.86, 0.86, 0.86)],
	["ground_grey", "Grava", 0.5, Color(1.0, 1.0, 1.0)],
	["rock_boulder_dry", "Roca", 0.24, Color(0.74, 0.76, 0.8)],
	["grass_ground", "Hierba verde", 0.3, Color(0.74, 1.2, 0.64)],
	["rocky_trail", "Lecho", 0.38, Color(0.95, 0.95, 0.95)],
	["damp_beach_sand", "Barro de orilla", 0.4, Color(0.9, 0.88, 0.84)],
	["snow_02", "Nieve", 0.3, Color(1.0, 1.0, 1.02)],
	["forest_ground_06", "Suelo de bosque", 0.32, Color(1.0, 1.0, 1.0)],
]
const TEXTURE_DIR: String = "res://assets/textures/terrain/polyhaven/"
## Threshold of the Terrain3D slope projection (0 to 0.99): beyond that steepness the texture is
## projected sideways instead of stretching along the slope.
const PROJECTION_THRESHOLD: float = 0.6

const T_GRASS: int = 0
const T_DRY: int = 1
const T_DIRT: int = 2
const T_GRAVEL: int = 3
const T_ROCK: int = 4
const T_LUSH: int = 5
const T_BED: int = 6
const T_MUD: int = 7
const T_SNOW: int = 8
const T_FOREST: int = 9


## Heights of a square map sampled at 1 m from [param origin] (x, z of the corner).
## [param height_fn] is [code]func(x: float, z: float) -> float[/code]. Returns
## [code]{"image": Image (RF), "heights": PackedFloat32Array}[/code].
static func build_heights(origin: Vector2, size: int, height_fn: Callable) -> Dictionary:
	var image: Image = Image.create_empty(size, size, false, Image.FORMAT_RF)
	var heights: PackedFloat32Array = PackedFloat32Array()
	heights.resize(size * size)
	for pz: int in size:
		for px: int in size:
			var h: float = height_fn.call(origin.x + px, origin.y + pz)
			heights[pz * size + px] = h
			image.set_pixel(px, pz, Color(h, 0.0, 0.0, 1.0))
	return {"image": image, "heights": heights}


## Same as [method build_heights] from heights that already exist (a row-major array).
static func image_from_heights(heights: PackedFloat32Array, size: int) -> Image:
	var image: Image = Image.create_empty(size, size, false, Image.FORMAT_RF)
	for pz: int in size:
		for px: int in size:
			image.set_pixel(px, pz, Color(heights[pz * size + px], 0.0, 0.0, 1.0))
	return image


static func height_at_pixel(heights: PackedFloat32Array, size: int, px: int, pz: int) -> float:
	return heights[clampi(pz, 0, size - 1) * size + clampi(px, 0, size - 1)]


## Slope in degrees at a pixel (central differences, 1 m between vertices).
static func slope_at_pixel(heights: PackedFloat32Array, size: int, px: int, pz: int) -> float:
	var dx: float = (height_at_pixel(heights, size, px + 1, pz) - height_at_pixel(heights, size, px - 1, pz)) * 0.5
	var dz: float = (height_at_pixel(heights, size, px, pz + 1) - height_at_pixel(heights, size, px, pz - 1)) * 0.5
	return rad_to_deg(atan(sqrt(dx * dx + dz * dz)))


## Control map. [param paint_fn] is [code]func(x, z, height, slope_deg) -> Vector3i[/code] with
## (base texture, overlay texture, blend 0 to 255).
static func build_control(origin: Vector2, size: int, heights: PackedFloat32Array, paint_fn: Callable) -> Image:
	var image: Image = Image.create_empty(size, size, false, Image.FORMAT_RF)
	for pz: int in size:
		for px: int in size:
			var paint: Vector3i = paint_fn.call(origin.x + px, origin.y + pz,
					height_at_pixel(heights, size, px, pz), slope_at_pixel(heights, size, px, pz))
			var base: int = paint.x
			var overlay: int = paint.y
			var blend: int = clampi(paint.z, 0, 255)
			# Terrain3D 1.0.2: base == overlay with blend 255 looks black.
			if base == overlay:
				blend = 0
			var bits: int = Terrain3DUtil.enc_base(base) | Terrain3DUtil.enc_overlay(overlay) \
					| Terrain3DUtil.enc_blend(blend)
			image.set_pixel(px, pz, Color(Terrain3DUtil.as_float(bits), 0.0, 0.0, 1.0))
	return image


## Color map. [param color_fn] is [code]func(x, z, height) -> Color[/code] (alpha is the roughness).
static func build_color(origin: Vector2, size: int, heights: PackedFloat32Array, color_fn: Callable) -> Image:
	var image: Image = Image.create_empty(size, size, false, Image.FORMAT_RGBA8)
	for pz: int in size:
		for px: int in size:
			image.set_pixel(px, pz, color_fn.call(origin.x + px, origin.y + pz, height_at_pixel(heights, size, px, pz)))
	return image


## The Terrain3D node, configured and filled with the three images, as a child of [param parent].
## [param assets] holds the textures (and the instancer meshes, if any); build it with
## [method build_assets]. [param world_layer] is the physics layer of the ground.
static func create_terrain(parent: Node, assets: Terrain3DAssets, images: Array[Image], origin: Vector2,
		world_layer: int) -> Terrain3D:
	var terrain := Terrain3D.new()
	terrain.name = "Terrain3D"
	parent.add_child(terrain)
	terrain.set_physics_process(false)
	terrain.region_size = Terrain3D.SIZE_256
	terrain.vertex_spacing = 1.0
	terrain.collision_mode = Terrain3DCollision.FULL_GAME
	terrain.collision_layer = world_layer
	terrain.collision_mask = world_layer
	# The material that the node itself creates is tweaked (assigning a new one in headless logs
	# errors from the dummy render server). No flat background outside the regions.
	terrain.material.world_background = Terrain3DMaterial.NONE
	# Softer transitions between textures (with the height blend of the watercolor textures) and
	# large-scale color variation so that the paint edges do not follow the 1 m grid of the control map.
	terrain.material.set_shader_param(&"blend_sharpness", 0.45)
	terrain.material.set_shader_param(&"enable_projection", true)
	terrain.material.set_shader_param(&"projection_threshold", PROJECTION_THRESHOLD)
	terrain.material.set_shader_param(&"enable_macro_variation", true)
	terrain.material.set_shader_param(&"macro_variation1", Color(0.86, 0.87, 0.83))
	terrain.material.set_shader_param(&"macro_variation2", Color(0.94, 0.9, 0.85))
	terrain.material.set_shader_param(&"macro_variation_slope", 0.4)
	terrain.assets = assets
	terrain.data.import_images(images, Vector3(origin.x, 0.0, origin.y), 0.0, 1.0)
	terrain.data.calc_height_range(true)
	return terrain


## Terrain3DAssets with the shared textures and, optionally, instancer meshes. Each mesh spec is
## [scene file name, name, lod0_range, casts shadows]; [param mesh_dir] is where the files are and
## [param mesh_materials] maps a mesh index to a material path that replaces the glTF's. The result
## is saved at [param save_path] and loaded again, which is what the node keeps.
static func build_assets(save_path: String, mesh_specs: Array[Array] = [], mesh_dir: String = "",
		mesh_materials: Dictionary = {}) -> Terrain3DAssets:
	var assets := Terrain3DAssets.new()
	for i: int in TEXTURES.size():
		var spec: Array = TEXTURES[i]
		var texture := Terrain3DTextureAsset.new()
		texture.name = spec[1]
		texture.albedo_texture = load(TEXTURE_DIR + spec[0] + "_alb_ht.png") as Texture2D
		texture.normal_texture = load(TEXTURE_DIR + spec[0] + "_nrm_rough.png") as Texture2D
		texture.uv_scale = spec[2]
		texture.detiling_rotation = 0.2
		texture.roughness = 0.0
		texture.normal_depth = 1.0
		texture.ao_strength = 0.0
		texture.albedo_color = spec[3]
		assets.set_texture(i, texture)
	for i: int in mesh_specs.size():
		var spec: Array = mesh_specs[i]
		var mesh_asset := Terrain3DMeshAsset.new()
		mesh_asset.name = spec[1]
		mesh_asset.scene_file = load(mesh_dir + spec[0]) as PackedScene
		mesh_asset.height_offset = 0.0
		mesh_asset.lod0_range = spec[2]
		mesh_asset.fade_margin = 8.0 if spec[2] < 100.0 else 20.0
		mesh_asset.cast_shadows = GeometryInstance3D.SHADOW_CASTING_SETTING_ON if spec[3] \
				else GeometryInstance3D.SHADOW_CASTING_SETTING_OFF
		if mesh_materials.has(i):
			mesh_asset.material_override = load(mesh_materials[i]) as Material
		assets.set_mesh_asset(i, mesh_asset)
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(save_path.get_base_dir()))
	var error: Error = assets.save(save_path)
	if error != OK:
		push_error("Terrain assets could not be saved (%s)" % error_string(error))
	return load(save_path) as Terrain3DAssets


## Deletes the old region files of [param dir] and saves the ones of the terrain.
static func save_regions(terrain: Terrain3D, dir: String) -> Array[String]:
	DirAccess.make_dir_recursive_absolute(ProjectSettings.globalize_path(dir))
	for file_name: String in DirAccess.get_files_at(dir):
		if file_name.begins_with("terrain3d") and file_name.get_extension() == "res":
			DirAccess.remove_absolute(dir.path_join(file_name))
	terrain.data_directory = dir
	terrain.data.save_directory(dir)
	var saved: Array[String] = []
	for file_name: String in DirAccess.get_files_at(dir):
		saved.append(file_name)
	return saved


## Terrain height without the get_height() flaw next to vertices (Terrain3D 1.0.2).
static func ground(terrain: Terrain3D, x: float, z: float) -> float:
	var flat: Vector3 = Vector3(x, 0.0, z)
	var vertex: Vector3 = flat.snapped(Vector3(1.0, 0.0, 1.0))
	if flat.distance_squared_to(vertex) < 0.0004:
		return terrain.data.get_height(vertex)
	return terrain.data.get_height(flat)
