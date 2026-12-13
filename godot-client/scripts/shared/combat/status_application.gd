class_name StatusApplication
extends Resource
## One application of a status on a hit or on a cast (CMB-46, docs/weapons.md section 5.2): the status plus, when it
## differs from the status's own data, the magnitude and the duration of this application, so that two abilities can
## grant the same status with different strength without duplicating it. Several of these in a list apply several
## statuses at once.

## The status to apply.
@export var status: StatusEffectDefinition
## Magnitude of this application (0 = the status's own; a fraction, 0 < x <= 1, for the CMB-46 kinds).
@export_range(0.0, 1.0) var magnitude: float = 0.0
## Duration of this application in seconds (0 = the status's own).
@export var duration_s: float = 0.0
## Stacks it adds (1-10; only a STACK status keeps more than one).
@export_range(1, 10) var stacks: int = 1
