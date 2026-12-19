package reconcile

import (
	"fmt"

	"github.com/Danielrp551/ruki-station/internal/identity"
	"github.com/Danielrp551/ruki-station/internal/seal"
)

// GroupKey returns the key of the group whose state on this machine is in the
// folder state, opened with id. It is for what travels in the group's files and
// is to be sealed on the disk too; each use has its own key, derived from it.
// The state is read without the lock, as Inspect does.
func GroupKey(id *identity.Identity, state string) (seal.EpochKey, error) {
	_, st, err := readStore(state, id.Machine)
	if err != nil {
		return seal.EpochKey{}, err
	}
	key, err := seal.Unwrap(st.Wrap, id.Age)
	if err != nil {
		return seal.EpochKey{}, fmt.Errorf("reconcile: the epoch key in this machine's state does not open with its identity: %w", err)
	}
	return key, nil
}
