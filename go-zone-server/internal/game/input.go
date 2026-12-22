package game

import (
	"math"

	"github.com/tangfire/tickfire/protocol"
)

// Input is one tick of player intent in simulation form: the same wire values
// as protocol.Input with the quantization helpers of the original
// scripts/shared/player_input.gd.
type Input struct {
	Tick    uint32
	MoveX   int8
	MoveY   int8
	Yaw     uint16
	Pitch   int16
	Buttons uint16
}

// FromProtocol converts a decoded wire input.
func FromProtocol(in protocol.Input) Input {
	return Input{
		Tick: in.Tick, MoveX: in.MoveX, MoveY: in.MoveY,
		Yaw: in.Yaw, Pitch: in.Pitch,
		// Keep the zone's substituted-input marker (bit 15, outside the
		// client ValidButtons mask): the action machine, the held-button
		// rules and the presence clock tell real inputs from the substitute.
		Buttons: in.Buttons & (protocol.ValidButtons | protocol.BtnSubstitut),
	}
}

// Move returns the quantized movement vector in [-1, 1].
func (in Input) Move() (float64, float64) {
	return float64(in.MoveX) / 127, float64(in.MoveY) / 127
}

// LookYaw returns the camera yaw in radians in [0, 2*PI).
func (in Input) LookYaw() float64 {
	return float64(in.Yaw) / 65536 * 2 * math.Pi
}

// LookPitch returns the camera pitch in radians in [-PI/2, PI/2].
func (in Input) LookPitch() float64 {
	return float64(in.Pitch) / 32767 * (math.Pi / 2)
}

// HasButton reports whether a button mask bit is set.
func (in Input) HasButton(b uint16) bool { return in.Buttons&b != 0 }

// Button bits (protocol package owns the wire values; these aliases keep the
// simulation code readable).
const (
	btnJump        = protocol.BtnJump
	btnSprint      = protocol.BtnSprint
	btnDodge       = protocol.BtnDodge
	btnPrimary     = protocol.BtnPrimary
	btnBlock       = protocol.BtnBlock
	btnAbility1    = protocol.BtnAbility1
	btnAbility2    = protocol.BtnAbility2
	btnAbility3    = protocol.BtnAbility3
	btnInteract    = protocol.BtnInteract
	btnSwapWpn     = protocol.BtnSwapWpn
	btnAimLeft     = protocol.BtnAimLeft
	btnConsum1     = protocol.BtnConsum1
	btnConsum2     = protocol.BtnConsum2
	btnSubstituted = protocol.BtnSubstitut
)

// NeutralInput is the spawn input: no movement, no buttons.
func NeutralInput(tick uint32) protocol.Input {
	return protocol.Input{Tick: tick}
}
