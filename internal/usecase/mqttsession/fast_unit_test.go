//go:build !integration

package mqttsession_test

import (
	"os"
	"testing"

	"github.com/WuKongIM/WuKongIM/pkg/db/dbtest"
)

func TestMain(m *testing.M) {
	os.Exit(dbtest.EnableFastUnitStorage(m))
}
