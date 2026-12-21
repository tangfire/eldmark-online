//go:build race

package game

// raceEnabled is true in -race builds: timing budgets are release-build
// measures (the race detector instruments every memory access).
const raceEnabled = true
