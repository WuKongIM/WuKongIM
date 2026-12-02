//go:build !integration

package transfer

import (
	"os"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/internal/engine"
)

func runWithFastStorage(m *testing.M) int {
	engine.SetTestFastStorage(true)
	defer engine.SetTestFastStorage(false)
	return m.Run()
}

func TestMain(m *testing.M) {
	os.Exit(runWithFastStorage(m))
}
