package game

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// The trajectory fixtures are shared with the Godot client:
//
//	godot-client/tests/fixtures/trajectory_v1.inputs.json   (this package's generator)
//	godot-client/tests/fixtures/trajectory_v1.states.json   (dumped by tools/dump_trajectory.gd)
//
// Regenerate after changing the input pattern:
//
//	go test ./internal/game/ -run TestTrajectoryParity -update-inputs
//	godot --headless --path ../../godot-client -s res://tools/dump_trajectory.gd
//
// and commit both files together.
var (
	updateInputs = flag.Bool("update-inputs", false,
		"rewrite trajectory_v1.inputs.json from the generator pattern")
	fixturesDir = filepath.Join("..", "..", "..", "godot-client", "tests", "fixtures")
	inputsPath  = filepath.Join(fixturesDir, "trajectory_v1.inputs.json")
	statesPath  = filepath.Join(fixturesDir, "trajectory_v1.states.json")
)

// trajRecord is one tick of quantized input in wire-field form (the same
// values PlayerInput.encode writes at offsets 4..11).
type trajRecord struct {
	MX     int8   `json:"mx"`
	MY     int8   `json:"my"`
	YawQ   uint16 `json:"yaw_q"`
	PitchQ int16  `json:"pitch_q"`
	Btn    uint16 `json:"btn"`
}

// generateTrajectory is the fixed input script both simulators replay. All
// movement values are canonical (length <= 127), so PlayerInput.quantized()
// on the Godot side is a no-op and both sides see identical numbers.
func generateTrajectory() []trajRecord {
	recs := make([]trajRecord, 0, 900)
	push := func(mx, my, yawQ int, btn int) {
		recs = append(recs, trajRecord{
			MX: int8(mx), MY: int8(my), YawQ: uint16(yawQ), Btn: uint16(btn),
		})
	}
	// sweep interpolates the look yaw from -> to (quantized steps) over n ticks.
	sweep := func(from, to, n int, mx, my int) {
		for i := 0; i < n; i++ {
			y := from + (to-from)*i/(n-1)
			push(mx, my, y, 0)
		}
	}
	idleN := func(n, yawQ int) {
		for i := 0; i < n; i++ {
			push(0, 0, yawQ, 0)
		}
	}

	idleN(60, 0)               // settle
	for i := 0; i < 120; i++ { // run straight forward
		push(0, 127, 0, 0)
	}
	sweep(0, 32768, 40, 0, 127) // 180 deg turn while running
	for i := 0; i < 60; i++ {   // strafe right
		push(127, 0, 32768, 0)
	}
	for i := 0; i < 60; i++ { // run backward
		push(0, -127, 32768, 0)
	}
	for i := 0; i < 60; i++ { // sprint forward
		push(0, 127, 32768, 2)
	}
	push(0, 127, 32768, 1) // jump (rising edge) with forward momentum
	for i := 0; i < 89; i++ {
		push(0, 127, 32768, 0)
	}
	sweep(32768, 49152, 45, 89, 89) // diagonal run with a 90 deg turn
	idleN(60, 49152)
	sweep(49152, 65535, 40, 0, 0)  // turn in place up to the wrap point
	sweep(65535, 1000, 40, 0, 127) // cross yaw 0 while running (wrap edge)
	for i := 0; i < 60; i++ {
		push(0, 127, 1000, 0)
	}
	idleN(60, 1000)
	return recs
}

// trajState mirrors the fields PlayerCharacter.get_state() exposes that the
// Go CharState also owns (JSON numbers come from the Godot dump).
type trajState struct {
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	Z             float64 `json:"z"`
	VX            float64 `json:"vx"`
	VY            float64 `json:"vy"`
	VZ            float64 `json:"vz"`
	Yaw           float64 `json:"yaw"`
	Grounded      bool    `json:"grounded"`
	PrevButtons   int     `json:"prev_buttons"`
	LastInputTick int     `json:"last_input_tick"`
	CoyoteTicks   int     `json:"coyote"`
	JumpBuffer    int     `json:"jump_buffer"`
}

func loadTrajectory(t *testing.T) (inputs []trajRecord, golden []trajState) {
	t.Helper()
	raw, err := os.ReadFile(inputsPath)
	if err != nil {
		t.Fatalf("read inputs: %v (regenerate with -update-inputs)", err)
	}
	if err := json.Unmarshal(raw, &inputs); err != nil {
		t.Fatalf("parse inputs: %v", err)
	}
	raw, err = os.ReadFile(statesPath)
	if err != nil {
		t.Fatalf("read golden states: %v\nregenerate with:\n"+
			"  godot --headless --path ../../godot-client -s res://tools/dump_trajectory.gd", err)
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatalf("parse golden states: %v", err)
	}
	return inputs, golden
}

// TestTrajectoryParity replays the fixed input trajectory through the Go
// simulation and compares every tick against the states the real Godot
// PlayerCharacter simulation produced. The accepted divergence is the
// error-handling strategy recorded in architecture/SIMULATION.md: bounded
// prediction correction, not bit-exact parity.
func TestTrajectoryParity(t *testing.T) {
	if *updateInputs {
		raw, err := json.MarshalIndent(generateTrajectory(), "", " ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(fixturesDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(inputsPath, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d ticks)", inputsPath, len(generateTrajectory()))
	}
	inputs, golden := loadTrajectory(t)
	if len(inputs) != len(golden) {
		t.Fatalf("length mismatch: %d inputs vs %d golden states", len(inputs), len(golden))
	}
	if len(inputs) < 600 {
		t.Fatalf("trajectory too short: %d ticks", len(inputs))
	}

	arena := DefaultArena()
	state := CharState{Grounded: true} // spawn: origin, on the floor, yaw 0

	const (
		// Measured on this trajectory (795 ticks, see TEST_RESULTS.md):
		// max position error 0.001 m — a constant offset because Godot bodies
		// rest on the collision margin (y=0.001) while Go keeps y=0 — and max
		// yaw error 0.000000 rad with zero grounded/counter mismatches. The
		// bounds leave an order of magnitude of headroom before a real
		// divergence (see architecture/SIMULATION.md for the strategy).
		maxPosErrBound    = 0.01 // metres, over the whole trajectory
		maxYawErrBound    = 0.005
		maxGroundMismatch = 6 // transition ticks allowed around the jump landing
	)
	var (
		maxPosErr     float64
		maxPosTick    int
		maxYawErr     float64
		maxYawTick    int
		groundMis     int
		groundMisTick = -1
		stateMis      int
		misTicks      []string
	)
	// Checkpoints around the jump (ticks 401-490) and at segment boundaries,
	// logged so the divergence story is visible in `go test -v` output.
	checkpoints := map[int]bool{
		100: true, 300: true, 400: true, 405: true, 410: true, 420: true,
		430: true, 440: true, 442: true, 450: true, 460: true, 470: true,
		480: true, 490: true, 495: true, 500: true, 600: true, 795: true,
	}
	for i, in := range inputs {
		gi := Input{
			Tick: uint32(i + 1), MoveX: in.MX, MoveY: in.MY,
			Yaw: in.YawQ, Pitch: in.PitchQ, Buttons: in.Btn,
		}
		state.Simulate(gi, RestOutput(), arena)
		g := golden[i]

		dx := state.Pos.X - g.X
		dy := state.Pos.Y - g.Y
		dz := state.Pos.Z - g.Z
		posErr := math.Sqrt(dx*dx + dy*dy + dz*dz)
		if posErr > maxPosErr {
			maxPosErr, maxPosTick = posErr, i+1
		}
		if checkpoints[i+1] {
			t.Logf("tick %4d err=%.4f go=(%.4f,%.4f,%.4f) gnd=%v | godot=(%.4f,%.4f,%.4f) gnd=%v",
				i+1, posErr, state.Pos.X, state.Pos.Y, state.Pos.Z, state.Grounded,
				g.X, g.Y, g.Z, g.Grounded)
		}
		yawErr := math.Abs(WrapPi(state.Yaw - g.Yaw))
		if yawErr > maxYawErr {
			maxYawErr, maxYawTick = yawErr, i+1
		}
		if state.Grounded != g.Grounded {
			groundMis++
			if groundMisTick < 0 {
				groundMisTick = i + 1
			}
		}
		if int(state.PrevButtons) != g.PrevButtons || int(state.LastInputTick) != g.LastInputTick ||
			state.CoyoteTicks != g.CoyoteTicks || state.JumpBufferTicks != g.JumpBuffer {
			stateMis++
			if len(misTicks) < 12 {
				misTicks = append(misTicks, fmt.Sprintf("t%d(go: pb=%d lit=%d coy=%d jb=%d | gd: pb=%d lit=%d coy=%d jb=%d)",
					i+1, state.PrevButtons, state.LastInputTick, state.CoyoteTicks, state.JumpBufferTicks,
					g.PrevButtons, g.LastInputTick, g.CoyoteTicks, g.JumpBuffer))
			}
		}
	}

	t.Logf("trajectory %d ticks: max pos err %.6f m @tick %d, max yaw err %.6f rad @tick %d",
		len(inputs), maxPosErr, maxPosTick, maxYawErr, maxYawTick)
	t.Logf("grounded mismatches=%d (first @tick %d), prev_buttons/last_input/counter mismatches=%d",
		groundMis, groundMisTick, stateMis)
	for _, line := range misTicks {
		t.Log(line)
	}

	if maxPosErr > maxPosErrBound {
		t.Errorf("position drift %.6f m > bound %.6f m (tick %d)", maxPosErr, maxPosErrBound, maxPosTick)
	}
	if maxYawErr > maxYawErrBound {
		t.Errorf("yaw drift %.6f rad > bound %.6f rad (tick %d)", maxYawErr, maxYawErrBound, maxYawTick)
	}
	if groundMis > maxGroundMismatch {
		t.Errorf("grounded mismatches %d > %d (first @tick %d)", groundMis, maxGroundMismatch, groundMisTick)
	}
	if stateMis > 0 {
		t.Errorf("button/counter state mismatches on %d ticks (must match exactly)", stateMis)
	}
}
