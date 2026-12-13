shader_type spatial;
render_mode unshaded, blend_mix, cull_disabled, depth_draw_never, fog_disabled, shadows_disabled;
// Capture ring on the ground (ART-17): a band along the edge of the circle that fills clockwise from the north with the
// color of the realm that is capturing, over a disc that fills from the center out. Contested: it blinks between the fill
// color and the warning one. Everything is driven by uniforms; the mesh is a flat plane in the XZ plane.

// Radius of the capture circle (m); the band is the outer `band` meters.
uniform float radius = 5.0;
uniform float band = 0.42;
// Fraction filled (0 to 1) and its colors.
uniform float fill : hint_range(0.0, 1.0) = 0.0;
uniform vec4 fill_color : source_color = vec4(0.5, 0.78, 0.91, 1.0);
uniform vec4 idle_color : source_color = vec4(0.74, 0.71, 0.65, 1.0);
uniform vec4 alert_color : source_color = vec4(1.0, 0.5, 0.2, 1.0);
// 1 when the capture is contested: the ring blinks.
uniform float contested : hint_range(0.0, 1.0) = 0.0;
// Overall opacity (the fade in and out).
uniform float alpha : hint_range(0.0, 1.0) = 1.0;

varying vec2 local_xz;

void vertex() {
	local_xz = VERTEX.xz;
}

void fragment() {
	float r = length(local_xz);
	// 0 at the north (-Z) and growing toward +X: clockwise seen from above.
	float turn = fract(atan(local_xz.x, -local_xz.y) / TAU);
	float inner_edge = radius - band;
	bool has_fill = fill > 0.0001;

	float in_band = smoothstep(inner_edge - 0.06, inner_edge, r) * (1.0 - smoothstep(radius - 0.03, radius + 0.04, r));
	float filled = has_fill ? 1.0 - smoothstep(fill - 0.004, fill + 0.004, turn) : 0.0;
	// A bright head where the fill ends, so that it reads as moving.
	float head = (has_fill && fill < 0.9999) ? 1.0 - smoothstep(0.0, 0.03, abs(turn - fill)) : 0.0;
	// Ticks every 10 %.
	float tick = 1.0 - smoothstep(0.0, 0.05, abs(fract(turn * 10.0 + 0.5) - 0.5));

	float pulse = step(0.5, fract(TIME * 2.6)) * contested;
	vec3 ring_fill = mix(fill_color.rgb, alert_color.rgb, pulse);
	vec3 band_color = mix(idle_color.rgb * 0.7, ring_fill, filled);
	band_color = mix(band_color, vec3(1.0), head * 0.55);
	band_color *= 1.0 - 0.25 * tick * (1.0 - filled * 0.5);
	float band_alpha = in_band * mix(0.62, 0.95, filled);

	// The disc fills from the center outward by the same fraction.
	float disc = 1.0 - smoothstep(inner_edge - 0.1, inner_edge, r);
	float reach = fill * inner_edge;
	float disc_filled = has_fill ? 1.0 - smoothstep(reach - 0.35, reach + 0.1, r) : 0.0;
	vec3 disc_color = mix(idle_color.rgb, ring_fill, disc_filled);
	float disc_alpha = disc * mix(0.07, 0.30, disc_filled);

	float blink = mix(1.0, 0.65 + 0.35 * pulse, contested);
	ALBEDO = band_alpha >= disc_alpha ? band_color : disc_color;
	ALPHA = max(band_alpha, disc_alpha) * alpha * blink;
}
