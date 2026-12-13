class_name ZonePoiPlacer
extends RefCounted
## Checks where the points of interest of a [ZoneLayout] stand (MUN-14): that the ground under each
## one is flat enough and dry, and that they keep their distance. The templates and their dressing
## arrive with MUN-57; the markers themselves are made by [ZoneMarkerBuilder].

const MAX_SLOPE_DEG: float = 10.0
const MIN_SPACING_M: float = 40.0


## Problems found, as text (empty if the placement is fine).
static func check(field: ZoneHeightField) -> PackedStringArray:
	var problems: PackedStringArray = PackedStringArray()
	var layout: ZoneLayout = field.layout
	for i: int in layout.pois.size():
		var poi: LayoutPoi = layout.pois[i]
		var at: Vector2 = poi.position
		if layout.distance_outside_playable(at) > -poi.flatten_radius_m:
			problems.append("poi %s is too close to the edge of the playable area" % poi.id)
		if field.is_water(at.x, at.y):
			problems.append("poi %s is in the water" % poi.id)
		var slope: float = field.slope_at(at.x, at.y)
		if slope > MAX_SLOPE_DEG:
			problems.append("poi %s stands on a %.1f degree slope (limit %.0f)" % [poi.id, slope, MAX_SLOPE_DEG])
		for j: int in range(i + 1, layout.pois.size()):
			if at.distance_to(layout.pois[j].position) < MIN_SPACING_M:
				problems.append("pois %s and %s are closer than %.0f m" % [poi.id, layout.pois[j].id, MIN_SPACING_M])
	return problems
