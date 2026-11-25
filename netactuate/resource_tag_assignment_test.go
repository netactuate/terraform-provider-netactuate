package netactuate

import (
	"errors"
	"testing"
)

func TestTagRemoveFromDeletedServerCountsAsRemoved(t *testing.T) {
	err := errors.New("got an ERROR response on POST /tags/688/remove-resource: code 422 / 422, response: validation_failed / identifier: [The identifier must be a valid mbpkgid]")
	if !tagAlreadyRemoved(err) {
		t.Fatal("removing a tag from a server that no longer exists must count as removed")
	}
}
