class_name ZoneRoadBuilder
extends RefCounted
## Roads of a [ZoneLayout] as 3D centerlines. The ground under them is already flattened by
## [ZoneHeightField]; this gives the line itself to the review cameras, the plan view and the validator.


## Centerline of [param road] every [param step] meters, with the ground height under each point.
static func centerline(field: ZoneHeightField, road: LayoutRoad, step: float = 4.0) -> PackedVector3Array:
	var out: PackedVector3Array = PackedVector3Array()
	var points: PackedVector2Array = road.points
	if points.size() < 2:
		return out
	var carry: float = 0.0
	out.append(Vector3(points[0].x, field.height_at(points[0].x, points[0].y), points[0].y))
	for i: int in points.size() - 1:
		var a: Vector2 = points[i]
		var b: Vector2 = points[i + 1]
		var length: float = a.distance_to(b)
		var at: float = step - carry
		while at <= length:
			var p: Vector2 = a.lerp(b, at / length)
			out.append(Vector3(p.x, field.height_at(p.x, p.y), p.y))
			at += step
		carry = length - (at - step)
	var last: Vector2 = points[points.size() - 1]
	out.append(Vector3(last.x, field.height_at(last.x, last.y), last.y))
	return out


static func length_of(road: LayoutRoad) -> float:
	var total: float = 0.0
	for i: int in road.points.size() - 1:
		total += road.points[i].distance_to(road.points[i + 1])
	return total
