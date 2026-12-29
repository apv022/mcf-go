//go:build race

package mcf

// The race detector makes the YAML library about 14 times slower, so time limits
// that prove linear work are wider with it.
const raceFactor = 4
