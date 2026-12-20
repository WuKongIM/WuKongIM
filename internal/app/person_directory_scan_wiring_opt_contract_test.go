package app

import (
	"context"
	"testing"

	clusterinfra "github.com/WuKongIM/WuKongIM/internal/infra/cluster"
	"github.com/WuKongIM/WuKongIM/internal/runtime/persondirectory"
	"github.com/WuKongIM/WuKongIM/pkg/cluster"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
)

type embeddedNodeScanDecorator struct {
	*cluster.Node
}

func (d *embeddedNodeScanDecorator) ListPersonDirectoryTaskPage(ctx context.Context, hashSlot metadb.HashSlot, after metadb.PersonDirectoryTaskCursor, limit int) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error) {
	return d.Node.ListPersonDirectoryTaskPage(ctx, hashSlot, after, limit)
}

// TestPersonDirectoryBufferedScanWiringOptContract verifies that production
// *cluster.Node wiring enables ListPersonDirectoryTaskPageInto through the
// infra adapter, while external decorators embedding *cluster.Node and
// overriding ListPersonDirectoryTaskPage do not accidentally promote the
// buffered method and bypass their override.
func TestPersonDirectoryBufferedScanWiringOptContract(t *testing.T) {
	type bufferedTaskSource interface {
		ListPersonDirectoryTaskPageInto(context.Context, metadb.HashSlot, metadb.PersonDirectoryTaskCursor, int, []metadb.PersonDirectoryTask) ([]metadb.PersonDirectoryTask, metadb.PersonDirectoryTaskCursor, bool, error)
	}

	var plainNode *cluster.Node
	var decorator persondirectory.TaskSource = &embeddedNodeScanDecorator{Node: plainNode}
	if _, promoted := decorator.(bufferedTaskSource); promoted {
		t.Fatal("decorator embedding *cluster.Node must not inherit ListPersonDirectoryTaskPageInto")
	}

	var wrapped persondirectory.TaskSource = clusterinfra.NewBufferedPersonDirectoryTaskSource(plainNode)
	if _, ok := wrapped.(bufferedTaskSource); !ok {
		t.Fatal("NewBufferedPersonDirectoryTaskSource(*cluster.Node) must satisfy ListPersonDirectoryTaskPageInto")
	}
}
