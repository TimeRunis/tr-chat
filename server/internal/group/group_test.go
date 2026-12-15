package group

import (
	"slices"
	"testing"

	"github.com/TimeRunis/tr-chat/server/internal/conversation"
)

// SQLite v9 stores these fingerprints. A retry after an upgrade must match the original request.
func TestGroupCreationDigestV9(t *testing.T) {
	const requestID = "1bf0037e-aea5-4ecd-b53e-e51c524edd19"
	const defaultDigest = "e84f3a4a705d10e5e717278ad53bbb427b54914eb87b465b75aca068f78887dc"
	count := int32(5)
	for _, tt := range []struct {
		history      *conversation.HistoryPolicy
		join, digest string
	}{
		{nil, "", defaultDigest},
		{&conversation.HistoryPolicy{Mode: "all"}, JoinApproval, defaultDigest},
		{&conversation.HistoryPolicy{Mode: "last", Count: &count}, JoinOpen, "15cecd7dbad739b57a228effbb7f35589614581cd8e556a90d4f851df01742d6"},
	} {
		group, err := prepareGroup(2, requestID, " Test ", []int64{3, 1, 3}, tt.history, tt.join)
		if err != nil || !slices.Equal(group.members, []int64{1, 2, 3}) || group.params.CreationDigest.String != tt.digest {
			t.Fatalf("unexpected creation parameters: %+v, err=%v", group, err)
		}
	}
}
