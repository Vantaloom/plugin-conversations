package store

import (
	"container/list"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const DefaultFDPoolCapacity = 192

type pooledFD struct {
	path    string
	file    *os.File
	refs    atomic.Int32
	evicted atomic.Bool
	closed  atomic.Bool
	elem    *list.Element
}

func (p *pooledFD) closeOnce() {
	if p.closed.CompareAndSwap(false, true) {
		_ = p.file.Close()
	}
}

func (p *pooledFD) release() {
	if p.refs.Add(-1) == 0 && p.evicted.Load() {
		p.closeOnce()
	}
}

// FDPool bounds the total number of concurrently cached read-only file descriptors across 20,000+ conversations,
// preventing EMFILE exhaustion on macOS/Linux while enabling lock-free concurrent pread (os.File.ReadAt) on hot segments.
type FDPool struct {
	mu      sync.Mutex
	cap     int
	openSem chan struct{}
	entries map[string]*pooledFD
	lru     *list.List
	closed  bool
}

func NewFDPool(capacity int) *FDPool {
	if capacity < 8 {
		capacity = 8
	}
	semCap := min(capacity, 64)
	return &FDPool{
		cap:     capacity,
		openSem: make(chan struct{}, semCap),
		entries: make(map[string]*pooledFD, capacity),
		lru:     list.New(),
	}
}

// Capacity returns the configured maximum cached descriptor count.
func (p *FDPool) Capacity() int {
	return p.cap
}

// ActiveCount returns the current number of cached open FDs in the pool (for telemetry & FD-watermark tests).
func (p *FDPool) ActiveCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

func (p *FDPool) evictIdleOne() bool {
	p.mu.Lock()
	var victim *pooledFD
	for el := p.lru.Back(); el != nil; el = el.Prev() {
		cand := el.Value.(*pooledFD)
		if cand.refs.Load() == 0 {
			p.lru.Remove(el)
			delete(p.entries, cand.path)
			cand.evicted.Store(true)
			victim = cand
			break
		}
	}
	p.mu.Unlock()
	if victim != nil {
		victim.closeOnce()
		return true
	}
	return false
}

func (p *FDPool) acquire(path string) (*pooledFD, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, os.ErrClosed
	}
	if existing, ok := p.entries[path]; ok {
		existing.refs.Add(1)
		p.lru.MoveToFront(existing.elem)
		p.mu.Unlock()
		return existing, nil
	}
	// Pre-evict before os.Open when already at capacity so hard ulimit -n 512 never spikes past cap!
	var preClose []*pooledFD
	for len(p.entries) >= p.cap && p.lru.Len() > 0 {
		back := p.lru.Back()
		victim := back.Value.(*pooledFD)
		p.lru.Remove(back)
		delete(p.entries, victim.path)
		victim.evicted.Store(true)
		if victim.refs.Load() == 0 {
			preClose = append(preClose, victim)
		}
	}
	p.mu.Unlock()

	for _, victim := range preClose {
		victim.closeOnce()
	}

	p.openSem <- struct{}{}
	var f *os.File
	var err error
	for attempt := range 6 {
		f, err = os.Open(path)
		if err == nil {
			break
		}
		if !IsEMFILE(err) {
			break
		}
		p.evictIdleOne()
		time.Sleep(time.Duration(attempt+1) * time.Millisecond)
	}
	<-p.openSem
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		_ = f.Close()
		return nil, os.ErrClosed
	}
	if existing, ok := p.entries[path]; ok {
		existing.refs.Add(1)
		p.lru.MoveToFront(existing.elem)
		p.mu.Unlock()
		_ = f.Close()
		return existing, nil
	}

	var toClose []*pooledFD
	for len(p.entries) >= p.cap && p.lru.Len() > 0 {
		back := p.lru.Back()
		victim := back.Value.(*pooledFD)
		p.lru.Remove(back)
		delete(p.entries, victim.path)
		victim.evicted.Store(true)
		if victim.refs.Load() == 0 {
			toClose = append(toClose, victim)
		}
	}

	entry := &pooledFD{
		path: path,
		file: f,
	}
	entry.refs.Store(1)
	entry.elem = p.lru.PushFront(entry)
	p.entries[path] = entry
	p.mu.Unlock()

	for _, victim := range toClose {
		victim.closeOnce()
	}
	return entry, nil
}

// ReadAt performs an atomic positional pread without mutating file offsets or holding pool locks during disk I/O.
func (p *FDPool) ReadAt(path string, dst []byte, offset int64) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	h, err := p.acquire(path)
	if err != nil {
		return 0, err
	}
	defer h.release()

	n, err := h.file.ReadAt(dst, offset)
	if err == io.EOF && n > 0 {
		return n, nil
	}
	return n, err
}

// Invalidate evicts a path from the pool (called before deleting or truncating a file).
func (p *FDPool) Invalidate(path string) {
	p.mu.Lock()
	victim, ok := p.entries[path]
	if ok {
		p.lru.Remove(victim.elem)
		delete(p.entries, path)
		victim.evicted.Store(true)
	}
	p.mu.Unlock()
	if ok && victim.refs.Load() == 0 {
		victim.closeOnce()
	}
}

// InvalidatePrefix evicts all cached descriptors inside dirPrefix (used when deleting or rewriting a conversation directory).
func (p *FDPool) InvalidatePrefix(dirPrefix string) {
	cleanPrefix := strings.TrimRight(filepath.Clean(dirPrefix), `/\`)
	if cleanPrefix == "" {
		return
	}
	var toClose []*pooledFD
	p.mu.Lock()
	for k, victim := range p.entries {
		ck := filepath.Clean(k)
		if ck == cleanPrefix || (len(ck) > len(cleanPrefix) && ck[:len(cleanPrefix)] == cleanPrefix && os.IsPathSeparator(ck[len(cleanPrefix)])) {
			p.lru.Remove(victim.elem)
			delete(p.entries, k)
			victim.evicted.Store(true)
			if victim.refs.Load() == 0 {
				toClose = append(toClose, victim)
			}
		}
	}
	p.mu.Unlock()
	for _, victim := range toClose {
		victim.closeOnce()
	}
}

func (p *FDPool) Close() {
	var toClose []*pooledFD
	p.mu.Lock()
	p.closed = true
	for k, victim := range p.entries {
		delete(p.entries, k)
		victim.evicted.Store(true)
		if victim.refs.Load() == 0 {
			toClose = append(toClose, victim)
		}
	}
	p.lru.Init()
	p.mu.Unlock()
	for _, victim := range toClose {
		victim.closeOnce()
	}
}
