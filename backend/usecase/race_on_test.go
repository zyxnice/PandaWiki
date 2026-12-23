//go:build race

package usecase

// raceSlowdown: how much slower code runs under the race detector, for
// tests with time limits.
const raceSlowdown = 20
