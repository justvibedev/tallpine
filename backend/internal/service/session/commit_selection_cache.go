package session

import (
	"container/list"
	"sync"
)

// commitSelectionCache is a small LRU of resolved selections. A nil cache
// caches nothing.
type commitSelectionCache struct {
	mu      sync.Mutex
	limit   int
	order   *list.List
	entries map[string]*list.Element
}

type commitSelectionEntry struct {
	key       string
	selection WorkspaceCommitSelection
}

func newCommitSelectionCache(limit int) *commitSelectionCache {
	return &commitSelectionCache{limit: limit, order: list.New(), entries: map[string]*list.Element{}}
}

func (c *commitSelectionCache) get(key string) (WorkspaceCommitSelection, bool) {
	if c == nil {
		return WorkspaceCommitSelection{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.entries[key]
	if !ok {
		return WorkspaceCommitSelection{}, false
	}
	c.order.MoveToFront(element)
	entry, _ := element.Value.(commitSelectionEntry)
	return entry.selection, true
}

func (c *commitSelectionCache) put(key string, selection WorkspaceCommitSelection) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if element, ok := c.entries[key]; ok {
		element.Value = commitSelectionEntry{key: key, selection: selection}
		c.order.MoveToFront(element)
		return
	}
	c.entries[key] = c.order.PushFront(commitSelectionEntry{key: key, selection: selection})
	for c.order.Len() > c.limit {
		oldest := c.order.Back()
		entry, _ := oldest.Value.(commitSelectionEntry)
		delete(c.entries, entry.key)
		c.order.Remove(oldest)
	}
}

func (c *commitSelectionCache) len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}
