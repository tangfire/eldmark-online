class_name ZoneLayerHash
extends RefCounted
## Hash of the gameplay layer of a zone scene (MUN-14).
##
## The gameplay layer is everything the dedicated server needs: the terrain heights, collision
## objects and shapes, markers, areas, groups, metadata and the exported values of scripts. Anything
## that is only seen (meshes, lights, particles, environment, cameras, sounds) is ignored, and so are
## node ids and the order of the saved resources, which change between generations without changing
## the zone. Two generations of a zone that give the same hash give the same gameplay.
##
## Usage: [code]ZoneLayerHash.compute(zone_root)[/code] on an instantiated scene that is in the tree, or
## [code]await ZoneLayerHash.of_scene(path, tree)[/code].

const DECIMALS: float = 0.0001

## Nodes that are drawn but do not take part in the simulation.
const VISUAL_ONLY: Array[String] = [
	"VisualInstance3D", "WorldEnvironment", "Camera3D", "AudioStreamPlayer3D", "AnimationPlayer",
	"AnimationTree", "Skeleton3D", "BoneAttachment3D", "SpringArm3D",
]


## Hash of the gameplay layer of the scene at [param path] as it is stored (hex sha256), or "" if it does not
## load. The scene is not put in the tree: there, the scripts of the zone build nodes and the terrain loads its
## regions depending on the timing and on what was loaded before in the process, and the hash came out different
## in every run. So the terrain's height maps are not in it either (they only exist once the terrain is in the
## tree): the terrain data is compared as region files. [param tree] is kept for the callers.
static func of_scene(path: String, tree: SceneTree) -> String:
	# Without the cache: whoever rebuilds the same path has to hash the new file, not the first one loaded.
	var scene: PackedScene = ResourceLoader.load(path, "", ResourceLoader.CACHE_MODE_IGNORE) as PackedScene
	if scene == null:
		return ""
	var node: Node = scene.instantiate()
	var result: String = compute(node)
	node.free()
	return result


## Hex sha256 of the canonical description of the gameplay layer under [param root].
static func compute(root: Node) -> String:
	var lines: PackedStringArray = describe(root)
	var context := HashingContext.new()
	context.start(HashingContext.HASH_SHA256)
	context.update("\n".join(lines).to_utf8_buffer())
	return context.finish().hex_encode()


## The canonical lines the hash is made of (useful to see what changed between two generations).
static func describe(root: Node) -> PackedStringArray:
	var lines: PackedStringArray = PackedStringArray()
	_walk(root, root, lines)
	return lines


static func _walk(node: Node, root: Node, lines: PackedStringArray) -> void:
	var visual: bool = _is_visual(node)
	if not visual:
		lines.append(_describe_node(node, root))
	if node.get_class() == "Terrain3D":
		return
	for child: Node in node.get_children():
		_walk(child, root, lines)


static func _is_visual(node: Node) -> bool:
	for visual_class: String in VISUAL_ONLY:
		if node.is_class(visual_class):
			return true
	return false


static func _describe_node(node: Node, root: Node) -> String:
	var parts: PackedStringArray = PackedStringArray()
	parts.append(str(root.get_path_to(node)))
	parts.append(node.get_class())
	if node is Node3D:
		parts.append("t=" + _canon((node as Node3D).transform))
	if node is CollisionObject3D:
		var body: CollisionObject3D = node as CollisionObject3D
		parts.append("layer=%d mask=%d" % [body.collision_layer, body.collision_mask])
	if node is CollisionShape3D:
		var shape_node: CollisionShape3D = node as CollisionShape3D
		parts.append("disabled=%s" % shape_node.disabled)
		parts.append("shape=" + _describe_shape(shape_node.shape))
	var groups: Array[String] = []
	for group_name: StringName in node.get_groups():
		if not String(group_name).begins_with("_"):
			groups.append(String(group_name))
	groups.sort()
	if not groups.is_empty():
		parts.append("groups=" + ",".join(groups))
	var metas: Array[String] = []
	for key: StringName in node.get_meta_list():
		metas.append("%s=%s" % [key, _canon(node.get_meta(key))])
	metas.sort()
	if not metas.is_empty():
		parts.append("meta=" + ";".join(metas))
	if node.get_script() != null:
		parts.append("vars=" + _script_vars(node))
	if node.get_class() == "Terrain3D":
		parts.append("terrain=" + _terrain_hash(node))
	return "|".join(parts)


static func _script_vars(node: Node) -> String:
	var values: Array[String] = []
	for property: Dictionary in node.get_property_list():
		if int(property["usage"]) & PROPERTY_USAGE_SCRIPT_VARIABLE == 0 \
				or int(property["usage"]) & PROPERTY_USAGE_STORAGE == 0:
			continue
		var prop_name: String = property["name"]
		var value: Variant = node.get(prop_name)
		if value is Object:
			continue
		values.append("%s=%s" % [prop_name, _canon(value)])
	values.sort()
	return ";".join(values)


static func _describe_shape(shape: Shape3D) -> String:
	if shape == null:
		return "none"
	var values: Array[String] = [shape.get_class()]
	for property: Dictionary in shape.get_property_list():
		if int(property["usage"]) & PROPERTY_USAGE_STORAGE == 0:
			continue
		var prop_name: String = property["name"]
		if prop_name in ["script", "resource_name", "resource_path", "resource_local_to_scene"]:
			continue
		values.append("%s=%s" % [prop_name, _canon(shape.get(prop_name))])
	return ",".join(values)


## Hash of the height maps of the regions (the data the physics and the navigation read) and
## of the collision settings. The paint and the instancer are visual and stay out of it.
static func _terrain_hash(terrain: Node) -> String:
	var context := HashingContext.new()
	context.start(HashingContext.HASH_SHA256)
	var data: Object = terrain.get("data")
	if data != null:
		var regions: Dictionary = data.call("get_regions_all")
		var keys: Array = regions.keys()
		keys.sort()
		for key: Variant in keys:
			var region: Object = regions[key]
			var image: Image = region.call("get_height_map") as Image
			context.update(str(key).to_utf8_buffer())
			if image != null:
				context.update(image.get_data())
	context.update(("%s|%s|%s|%s" % [terrain.get("collision_mode"), terrain.get("collision_layer"),
			terrain.get("collision_mask"), terrain.get("vertex_spacing")]).to_utf8_buffer())
	return context.finish().hex_encode()


## Text of a value with its floats rounded, so that the last decimal of a generation on another
## machine does not change the hash.
static func _canon(value: Variant) -> String:
	match typeof(value):
		TYPE_FLOAT:
			return "%.4f" % snappedf(value as float, DECIMALS)
		TYPE_VECTOR2, TYPE_VECTOR3, TYPE_VECTOR4, TYPE_QUATERNION, TYPE_COLOR, TYPE_PLANE:
			return _canon_floats(value)
		TYPE_TRANSFORM3D:
			var xform: Transform3D = value
			return "%s/%s" % [_canon(xform.basis.x) + _canon(xform.basis.y) + _canon(xform.basis.z), _canon(xform.origin)]
		TYPE_BASIS:
			var basis: Basis = value
			return _canon(basis.x) + _canon(basis.y) + _canon(basis.z)
		TYPE_PACKED_VECTOR3_ARRAY:
			var packed: PackedVector3Array = value
			return _hash_floats(_flatten3(packed))
		TYPE_PACKED_VECTOR2_ARRAY:
			var packed2: PackedVector2Array = value
			var flat2: PackedFloat32Array = PackedFloat32Array()
			for point: Vector2 in packed2:
				flat2.append(point.x)
				flat2.append(point.y)
			return _hash_floats(flat2)
		TYPE_PACKED_FLOAT32_ARRAY:
			return _hash_floats(value as PackedFloat32Array)
		TYPE_ARRAY:
			var items: Array[String] = []
			for item: Variant in value as Array:
				items.append(_canon(item))
			return "[" + ",".join(items) + "]"
		TYPE_DICTIONARY:
			var dict: Dictionary = value
			var entries: Array[String] = []
			for key: Variant in dict:
				entries.append("%s:%s" % [_canon(key), _canon(dict[key])])
			entries.sort()
			return "{" + ",".join(entries) + "}"
		_:
			return var_to_str(value)


static func _canon_floats(value: Variant) -> String:
	var parts: Array[String] = []
	match typeof(value):
		TYPE_VECTOR2:
			var v2: Vector2 = value
			parts.assign([_canon(v2.x), _canon(v2.y)])
		TYPE_VECTOR3:
			var v3: Vector3 = value
			parts.assign([_canon(v3.x), _canon(v3.y), _canon(v3.z)])
		TYPE_VECTOR4:
			var v4: Vector4 = value
			parts.assign([_canon(v4.x), _canon(v4.y), _canon(v4.z), _canon(v4.w)])
		TYPE_QUATERNION:
			var q: Quaternion = value
			parts.assign([_canon(q.x), _canon(q.y), _canon(q.z), _canon(q.w)])
		TYPE_COLOR:
			var c: Color = value
			parts.assign([_canon(c.r), _canon(c.g), _canon(c.b), _canon(c.a)])
		TYPE_PLANE:
			var plane: Plane = value
			parts.assign([_canon(plane.normal), _canon(plane.d)])
	return "(" + ",".join(parts) + ")"


static func _flatten3(points: PackedVector3Array) -> PackedFloat32Array:
	var flat: PackedFloat32Array = PackedFloat32Array()
	flat.resize(points.size() * 3)
	for i: int in points.size():
		flat[i * 3] = points[i].x
		flat[i * 3 + 1] = points[i].y
		flat[i * 3 + 2] = points[i].z
	return flat


static func _hash_floats(values: PackedFloat32Array) -> String:
	var rounded: PackedFloat32Array = PackedFloat32Array()
	rounded.resize(values.size())
	for i: int in values.size():
		rounded[i] = snappedf(values[i], DECIMALS)
	var context := HashingContext.new()
	context.start(HashingContext.HASH_SHA256)
	context.update(rounded.to_byte_array())
	return "%d:%s" % [values.size(), context.finish().hex_encode().substr(0, 16)]
