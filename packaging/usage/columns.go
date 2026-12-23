package main

import (
	"os"
	"strconv"
)

// COLUMNS also makes redirected reports reproducible. Bound padding even if
// the environment or terminal describes an unusually wide screen.
func terminalColumns(out *os.File) int {
	cols, err := strconv.Atoi(os.Getenv("COLUMNS"))
	if err != nil || cols <= 0 {
		cols = ttyColumns(out)
	}
	if cols <= 0 {
		return 100
	}
	return min(cols, 512)
}
