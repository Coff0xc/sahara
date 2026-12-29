package terminal

import (
	"errors"
	"path"
	"strings"
	"time"
)

// The base snapshot is materialized at node boot. Only the mutable overlay
// and changes to parent directory timestamps are stored per connection.
type virtualFileState struct {
	owner    string
	created  time.Time
	modified time.Time
	revision uint64
	overlay  bool
}

func (tree *VirtualTree) fileState(file string) virtualFileState {
	if info, ok := tree.metadata[file]; ok {
		return info
	}
	owner := "root"
	if file == "/home/deploy" || strings.HasPrefix(file, "/home/deploy/") {
		owner = "deploy"
	}
	at := tree.bootTime()
	return virtualFileState{owner: owner, created: at, modified: at, revision: 1}
}

func (tree *VirtualTree) mayChange(file, user string) bool {
	if !tree.Writable(file, user) {
		return false
	}
	entry, parent := tree.metadata[file], tree.metadata[path.Dir(file)]
	return user == "root" || (!entry.overlay || entry.owner == user) && (!parent.overlay || parent.owner == user)
}

func (tree *VirtualTree) markModified(file string, at time.Time) {
	info := tree.fileState(file)
	info.modified = at
	info.revision++
	tree.metadata[file] = info
}

func (tree *VirtualTree) recordWrite(file, owner string, create bool) {
	if tree.metadata == nil {
		tree.metadata = make(map[string]virtualFileState)
	}
	now := tree.now()
	if !create {
		tree.markModified(file, now)
		return
	}
	tree.metadata[file] = virtualFileState{owner: owner, created: now, modified: now, revision: 1, overlay: true}
	tree.markModified(path.Dir(file), now)
}

func (tree *VirtualTree) makeDirectory(directory, user string, parents bool) error {
	if tree.Dirs[directory] && !parents {
		return errors.New("file exists")
	}
	var missing []string
	for current := directory; !tree.Dirs[current]; current = path.Dir(current) {
		if _, exists := tree.Files[current]; exists {
			return errNotDirectory
		}
		if !tree.mayChange(current, user) {
			return errPermission
		}
		if !parents && !tree.Dirs[path.Dir(current)] {
			return errNotExist
		}
		missing = append(missing, current)
		if len(tree.Dirs)+len(tree.Files)+len(missing) > MaxEntries {
			return errQuota
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		tree.Dirs[missing[i]] = true
		tree.recordWrite(missing[i], user, true)
	}
	return nil
}

func (tree *VirtualTree) removeEntry(file, user string, recursive bool) error {
	if _, exists := tree.Files[file]; !exists && !tree.Dirs[file] {
		return errNotExist
	}
	if !tree.metadata[file].overlay || !tree.mayChange(file, user) {
		return errPermission
	}
	if tree.Dirs[file] {
		if !recursive {
			return errIsDirectory
		}
		// Check the entire subtree before deleting the first entry.
		prefix := file + "/"
		var children []string
		for item, info := range tree.metadata {
			if strings.HasPrefix(item, prefix) {
				if !info.overlay || !tree.mayChange(item, user) {
					return errPermission
				}
				children = append(children, item)
			}
		}
		for _, child := range children {
			delete(tree.Files, child)
			delete(tree.Dirs, child)
			delete(tree.metadata, child)
		}
	}
	delete(tree.Files, file)
	delete(tree.Dirs, file)
	delete(tree.metadata, file)
	tree.markModified(path.Dir(file), tree.now())
	return nil
}
