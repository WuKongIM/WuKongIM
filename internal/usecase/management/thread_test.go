package management

import (
	"testing"

	"github.com/WuKongIM/WuKongIM/internal/contracts/protocolmeta"
	metadb "github.com/WuKongIM/WuKongIM/pkg/db/meta"
	"github.com/stretchr/testify/require"
)

func TestManagementFiltersAndRejectsThreadChannels(t *testing.T) {
	app := &App{}
	const tid = "t1/2/100/ZzE"
	require.True(t, app.isInternalBusinessChannelID(tid))
	require.False(t, app.businessChannelMatches(metadb.Channel{ChannelID: "other", ChannelType: int64(protocolmeta.ChannelTypeThread)}, 0, ""))
	_, _, err := app.validateExistingBusinessChannelKey(tid, int64(protocolmeta.ChannelTypeThread))
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)
	_, _, err = app.validateExistingBusinessChannelKey("g1", int64(protocolmeta.ChannelTypeThread))
	require.ErrorIs(t, err, metadb.ErrInvalidArgument)
}
