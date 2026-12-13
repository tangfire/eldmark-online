class_name StatusApplicationTicks
extends RefCounted
## A [StatusApplication] already converted by [CombatCatalog]: ids and ticks (server only).

## ID of the [StatusTicks] to apply.
var status_id: int = 0
## Magnitude of this application (0 = the status's own).
var magnitude: float = 0.0
## Duration in ticks (0 = the status's own).
var duration_ticks: int = 0
## Stacks it adds.
var stacks: int = 1
