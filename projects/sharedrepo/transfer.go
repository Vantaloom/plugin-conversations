package sharedrepo

import (
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/plumbing/revlist"
	"github.com/go-git/go-git/v5/plumbing/storer"
)

// transfer copies into dst every object reachable from want in src that dst does not have — git fetch / push
// between two repositories on this disk, without a transport. haves are commits dst already has (their history is
// skipped when src has them too).
func transfer(src, dst storer.EncodedObjectStorer, want plumbing.Hash, haves ...plumbing.Hash) error {
	if want.IsZero() {
		return nil
	}
	if dst.HasEncodedObject(want) == nil {
		return nil
	}
	var ignore []plumbing.Hash
	for _, h := range haves {
		if !h.IsZero() && src.HasEncodedObject(h) == nil {
			ignore = append(ignore, h)
		}
	}
	hashes, err := revlist.Objects(src, []plumbing.Hash{want}, ignore)
	if err != nil {
		return fmt.Errorf("list objects of %s: %w", short(want), err)
	}
	for _, h := range hashes {
		if dst.HasEncodedObject(h) == nil {
			continue
		}
		obj, err := src.EncodedObject(plumbing.AnyObject, h)
		if err != nil {
			return fmt.Errorf("read object %s: %w", short(h), err)
		}
		if _, err := dst.SetEncodedObject(obj); err != nil {
			return fmt.Errorf("write object %s: %w", short(h), err)
		}
	}
	return nil
}

// ancestors is every commit reachable from h (h included); zero = none.
func ancestors(s storer.EncodedObjectStorer, h plumbing.Hash) (map[plumbing.Hash]bool, error) {
	seen := map[plumbing.Hash]bool{}
	if h.IsZero() {
		return seen, nil
	}
	queue := []plumbing.Hash{h}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if seen[cur] {
			continue
		}
		seen[cur] = true
		c, err := object.GetCommit(s, cur)
		if err != nil {
			return nil, fmt.Errorf("read commit %s: %w", short(cur), err)
		}
		queue = append(queue, c.ParentHashes...)
	}
	return seen, nil
}

// aheadBehind counts the commits base has that tip does not (ahead) and tip has that base does not (behind).
func aheadBehind(s storer.EncodedObjectStorer, base, tip plumbing.Hash) (ahead, behind int, err error) {
	if base == tip {
		return 0, 0, nil
	}
	a, err := ancestors(s, base)
	if err != nil {
		return 0, 0, err
	}
	b, err := ancestors(s, tip)
	if err != nil {
		return 0, 0, err
	}
	for h := range a {
		if !b[h] {
			ahead++
		}
	}
	for h := range b {
		if !a[h] {
			behind++
		}
	}
	return ahead, behind, nil
}
