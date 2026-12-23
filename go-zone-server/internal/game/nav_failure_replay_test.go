package game

import (
	"encoding/json"
	"math"
	"os"
	"sort"
	"testing"
)

// M7-03 §C replay: load navigation failure records captured from a real zone
// (/debug/nav-failures) and replay them on the real Vado geometry. The test
// is gated by M7_NAV_REPLAY=<path> so normal test runs are unaffected; it
// re-runs the bounded search to confirm the recorded classification, explains
// goal-snap failures from the actual floor layers, and checks whether the
// snapped floor goal is reachable.
func TestNavFailureReplay(t *testing.T) {
	path := os.Getenv("M7_NAV_REPLAY")
	if path == "" {
		t.Skip("M7_NAV_REPLAY not set: nav failure replay disabled")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Records []NavFailureRecord `json:"records"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Records) == 0 {
		t.Fatal("no navigation failure records to replay")
	}
	arena, err := VadoArena()
	if err != nil {
		t.Fatal(err)
	}
	w := NewWorld(arena)
	w.AddFortress(VadoFortDefinition(), VadoFortressLayout(), 0)
	gate := w.gateBlocker()
	ng := w.Arena.Geometry.nav()

	type summary struct {
		total, matched          int
		goalSnap                int
		goalSnapVertical        int
		goalSnapGateBlocked     int
		goalSnapNoLayer         int
		goalSnapWithinTolerance int
		adjustedReachable       int
		adjustedUnreachable     int
		adjustedStartSnapFail   int
		verticalDeltas          []float64
		unreachable             int
		replayMismatch          int
	}
	var sum summary
	for i, rec := range doc.Records {
		sum.total++
		ng.mu.Lock()
		_, reached0, reason0, expansions0 := ng.findPath(rec.From, rec.To, rec.Realm, gate)
		ng.mu.Unlock()
		if reason0.String() == rec.Reason && !reached0 && expansions0 == rec.Expansions {
			sum.matched++
		} else {
			sum.replayMismatch++
			t.Errorf("record %d tick=%d: replay reason=%s reached=%v expansions=%d, recorded=%s expansions=%d",
				i, rec.Tick, reason0, reached0, expansions0, rec.Reason, rec.Expansions)
		}
		if rec.Reason == "goal_snap_failed" {
			sum.goalSnap++
			// Reproduce snapNode's search window to explain why the goal
			// failed to snap: is there a floor layer within the vertical
			// same-floor tolerance, only missing horizontally, or none?
			blockedGate := gateBlocksRealm(rec.Realm, gate)
			cx := int(math.Floor(rec.To.X / NpcNavCellSize))
			cz := int(math.Floor(rec.To.Z / NpcNavCellSize))
			rad := int(math.Ceil(NpcNavGoalSnap / NpcNavCellSize))
			bestLayerY := 0.0
			bestDelta := math.Inf(1)
			bestDist := math.Inf(1)
			hasLayer := false
			withinTol := false
			gateBlocked := false
			ng.mu.Lock()
			for dx := -rad; dx <= rad; dx++ {
				for dz := -rad; dz <= rad; dz++ {
					gx, gz := cx+dx, cz+dz
					ccx, ccz := ng.cellCenter(gx, gz)
					hd := math.Hypot(ccx-rec.To.X, ccz-rec.To.Z)
					if hd > NpcNavGoalSnap {
						continue
					}
					for _, l := range ng.cell(gx, gz).layers {
						hasLayer = true
						d := math.Abs(l.y - rec.To.Y)
						if d <= NpcSameFloorTol {
							withinTol = true
							if l.gate && blockedGate {
								gateBlocked = true
							}
						}
						if d < bestDelta {
							bestDelta = d
							bestLayerY = l.y
							bestDist = hd
						}
					}
				}
			}
			ng.mu.Unlock()
			if !hasLayer {
				sum.goalSnapNoLayer++
			}
			if withinTol {
				sum.goalSnapWithinTolerance++
				if gateBlocked {
					sum.goalSnapGateBlocked++
				}
			} else {
				sum.goalSnapVertical++
			}
			sum.verticalDeltas = append(sum.verticalDeltas, bestDelta)
			adj := Vec3{X: rec.To.X, Y: bestLayerY, Z: rec.To.Z}
			ng.mu.Lock()
			path2, reached2, reason2, _ := ng.findPath(rec.From, adj, rec.Realm, gate)
			ng.mu.Unlock()
			if reached2 && len(path2) > 0 {
				sum.adjustedReachable++
			} else if reason2 == NavFailStartSnap {
				sum.adjustedStartSnapFail++
			} else {
				sum.adjustedUnreachable++
			}
			if i < 8 {
				t.Logf("replay#%d tick=%d from=(%.2f,%.2f,%.2f) to=(%.2f,%.2f,%.2f) nearestLayer=(Y=%.2f hd=%.2f deltaY=%.2f) withinTol=%v gateBlocked=%v adjustedGoalY=%.2f reached=%v reason=%s pathLen=%d",
					i, rec.Tick, rec.From.X, rec.From.Y, rec.From.Z, rec.To.X, rec.To.Y, rec.To.Z,
					bestLayerY, bestDist, bestDelta, withinTol, gateBlocked, bestLayerY, reached2, reason2, len(path2))
			}
		} else if rec.Reason == "unreachable" {
			sum.unreachable++
			ng.mu.Lock()
			layers := append([]navLayer(nil), ng.cell(int(math.Floor(rec.To.X)), int(math.Floor(rec.To.Z))).layers...)
			ng.mu.Unlock()
			if i < 100 && sum.unreachable <= 6 {
				t.Logf("replay-unreachable tick=%d from=(%.2f,%.2f,%.2f) to=(%.2f,%.2f,%.2f) goalCellLayers=%d expansions=%d",
					rec.Tick, rec.From.X, rec.From.Y, rec.From.Z, rec.To.X, rec.To.Y, rec.To.Z, len(layers), rec.Expansions)
			}
		}
	}
	sort.Float64s(sum.verticalDeltas)
	median := 0.0
	if len(sum.verticalDeltas) > 0 {
		median = sum.verticalDeltas[len(sum.verticalDeltas)/2]
	}
	minDelta, maxDelta := 0.0, 0.0
	if len(sum.verticalDeltas) > 0 {
		minDelta = sum.verticalDeltas[0]
		maxDelta = sum.verticalDeltas[len(sum.verticalDeltas)-1]
	}
	t.Logf("NAV_REPLAY_SUMMARY total=%d matched=%d mismatch=%d goalSnap=%d goalSnapVertical=%d goalSnapNoLayer=%d goalSnapWithinTolerance=%d goalSnapGateBlocked=%d adjustedReachable=%d adjustedUnreachable=%d adjustedStartSnapFail=%d verticalDelta[min=%.2f med=%.2f max=%.2f] unreachable=%d",
		sum.total, sum.matched, sum.replayMismatch, sum.goalSnap, sum.goalSnapVertical, sum.goalSnapNoLayer,
		sum.goalSnapWithinTolerance, sum.goalSnapGateBlocked, sum.adjustedReachable, sum.adjustedUnreachable,
		sum.adjustedStartSnapFail, minDelta, median, maxDelta, sum.unreachable)
	if sum.replayMismatch != 0 {
		t.Fatalf("replay mismatches = %d", sum.replayMismatch)
	}
	if sum.goalSnapWithinTolerance != 0 {
		t.Fatalf("goal_snap_failed records with a within-tolerance layer = %d (classification not explained by vertical delta)", sum.goalSnapWithinTolerance)
	}
}
