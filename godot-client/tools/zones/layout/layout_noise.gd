class_name LayoutNoise
extends Resource
## One noise layer of the relief: the [FastNoiseLite] parameters as data.

@export var noise_seed: int = 1
@export var frequency: float = 0.01
@export var octaves: int = 3
@export var ridged: bool = false
## Height range added by the layer (meters): the noise in [-1, 1] times this.
@export var amplitude: float = 4.0
## Weight of the layer inside the playable rectangle (1 everywhere, lower to keep the play area calm).
@export_range(0.0, 1.0) var playable_weight: float = 1.0


func make_noise() -> FastNoiseLite:
	var noise := FastNoiseLite.new()
	noise.seed = noise_seed
	noise.frequency = frequency
	noise.fractal_octaves = octaves
	if ridged:
		noise.fractal_type = FastNoiseLite.FRACTAL_RIDGED
	return noise
