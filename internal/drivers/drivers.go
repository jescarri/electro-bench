// Package drivers is the one list of the jig's drivers.
package drivers

import "github.com/jescarri/electro-bench/internal/core"

// All returns every driver, in the order they start. They reach their safe state in the opposite order.
func All() []core.Driver {
	return []core.Driver{}
}
