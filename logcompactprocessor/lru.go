// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package logcompactprocessor // import "github.com/zmour/otel-logcompact-processor/logcompactprocessor"

import (
	"container/list"
	"time"
)

// templateEntry is the state kept for one template ID.
type templateEntry struct {
	id        string
	canonical string
	seen      int
	sent      bool
	lastSent  time.Time
	elem      *list.Element
}

// templateCache is a fixed-size LRU of template entries keyed by ID. It is
// not safe for concurrent use.
type templateCache struct {
	max   int
	order *list.List // front = most recently used
	byID  map[string]*templateEntry
}

func newTemplateCache(maxEntries int) *templateCache {
	return &templateCache{max: maxEntries, order: list.New(), byID: make(map[string]*templateEntry)}
}

// get returns the entry for id and marks it as recently used.
func (c *templateCache) get(id string) *templateEntry {
	e := c.byID[id]
	if e != nil {
		c.order.MoveToFront(e.elem)
	}
	return e
}

// add inserts a new entry, evicting the least recently used one if needed.
func (c *templateCache) add(id, canonical string) *templateEntry {
	e := &templateEntry{id: id, canonical: canonical}
	e.elem = c.order.PushFront(e)
	c.byID[id] = e
	for c.order.Len() > c.max {
		old := c.order.Back()
		c.order.Remove(old)
		delete(c.byID, old.Value.(*templateEntry).id)
	}
	return e
}

func (c *templateCache) len() int { return c.order.Len() }
