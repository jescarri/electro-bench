// Package drivers is the one list of the jig's drivers.
package drivers

import (
	"github.com/jescarri/electro-bench/internal/benchconfig"
	"github.com/jescarri/electro-bench/internal/core"
	"github.com/jescarri/electro-bench/internal/drivers/board"
)

// All returns every driver, in the order they start. They reach their safe state in the opposite order.
func All(bench *benchconfig.Config, esptool string) []core.Driver {
	return []core.Driver{
		board.New(board.Options{Boards: bench.Boards, Esptool: esptool}),
	}
}
