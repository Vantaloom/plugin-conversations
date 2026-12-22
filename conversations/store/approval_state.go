package store

import (
	"time"
)

func (e *Engine) checkpointLoop() {
	defer close(e.flushDone)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-e.stopFlush:
			return
		case <-ticker.C:
			e.flushDirtyCheckpoints()
		}
	}
}

func (e *Engine) flushDirtyCheckpoints() {
	e.cacheMu.Lock()
	snapshot := make([]*convEntry, 0, e.activeLRU.Len())
	for el := e.activeLRU.Front(); el != nil; el = el.Next() {
		snapshot = append(snapshot, el.Value.(*convEntry))
	}
	e.cacheMu.Unlock()

	for _, ce := range snapshot {
		if !ce.writeMu.TryLock() {
			continue
		}
		if !ce.deleted {
			if ce.dirtyIndex && ce.idx != nil {
				e.ioSem <- struct{}{}
				_ = WriteRoundsIdxFile(ce.dir, ce.idx, false)
				<-e.ioSem
				ce.dirtyIndex = false
			}
			if ce.dirtyManifest {
				e.ioSem <- struct{}{}
				_ = writeManifestLocked(ce, false)
				<-e.ioSem
				ce.dirtyManifest = false
			}
		}
		ce.writeMu.Unlock()
	}
	e.trimActiveCacheOverflow()
}

func (e *Engine) Close() error {
	if !e.closed.CompareAndSwap(false, true) {
		return nil
	}
	close(e.stopFlush)
	<-e.flushDone
	e.cacheMu.Lock()
	e.activeLRU.Init()
	e.cacheMu.Unlock()

	e.dirMu.RLock()
	allEntries := make([]*convEntry, 0, len(e.entries))
	for _, ce := range e.entries {
		allEntries = append(allEntries, ce)
	}
	e.dirMu.RUnlock()

	for _, ce := range allEntries {
		ce.writeMu.Lock()
		ce.lruElem = nil
		e.evictEntryResourcesLocked(ce, true)
		ce.writeMu.Unlock()
	}

	e.subMu.Lock()
	for id, s := range e.subs {
		delete(e.subs, id)
		close(s.ch)
	}
	e.subMu.Unlock()

	e.fdPool.Close()
	e.zstd.Close()
	return nil
}

func (e *Engine) flushLiveEventsLocked(ce *convEntry, idx *ConvIndex) {
	if len(ce.liveEvents) == 0 {
		return
	}
	for id, rec := range ce.liveEvents {
		wasStreaming := rec.IsStreaming
		rec.IsStreaming = false
		if rec.Status == "running" {
			rec.Status = "done"
		}
		if loc, err := e.appendJSONLRecordLocked(ce, idx, rec); err == nil {
			idx.RecentLocs[id] = loc
			if idx.Rounds.Len() > 0 {
				lastRoundIdx := uint32(idx.Rounds.Len() - 1)
				if base, hasBase := ce.liveBaseline[id]; hasBase {
					_, isLead := idx.RoundByID[id]
					e.reconcileRoundEventDeltaLocked(ce, idx, lastRoundIdx, isLead, &base, rec)
				}
				if rec.Kind == "assistant" || rec.Kind == "done" {
					lastR := idx.Rounds.Ptr(lastRoundIdx)
					hadFinal := (lastR.Flags & roundFlagHasFinal) != 0
					lastR.FinalSeg = loc.Seg
					lastR.FinalOffset = loc.Offset
					lastR.FinalLen = loc.Length
					lastR.Flags |= roundFlagHasFinal
					if wasStreaming && !hadFinal && lastR.MidCount > 0 {
						lastR.MidCount--
					}
				}
			}
		}
		delete(ce.liveEvents, id)
		delete(ce.liveBaseline, id)
	}
}

func (e *Engine) ensureIndexLocked(ce *convEntry) (*ConvIndex, error) {
	if ce.idx == nil {
		idx, err := LoadOrRebuildIndex(ce.dir, e.fdPool)
		if err != nil {
			return nil, err
		}
		ce.idx = idx
		ce.mu.Lock()
		if ce.header.GetRoundCount() != uint32(idx.Rounds.Len()) || ce.header.GetEventCount() != idx.EventCount || ce.header.GetTotalVolume() != idx.TotalVol {
			ce.header.RoundCount = uint32(idx.Rounds.Len())
			ce.header.EventCount = idx.EventCount
			ce.header.TotalVolume = idx.TotalVol
		}
		ce.mu.Unlock()
	}
	e.touchActiveCache(ce)
	return ce.idx, nil
}

func (e *Engine) touchActiveCache(ce *convEntry) {
	e.cacheMu.Lock()
	if ce.lruElem != nil {
		e.activeLRU.MoveToFront(ce.lruElem)
	} else {
		ce.lruElem = e.activeLRU.PushFront(ce)
	}
	over := e.activeLRU.Len() > e.cacheLimit
	e.cacheMu.Unlock()

	if over {
		e.trimActiveCacheOverflow()
	}
}

func (e *Engine) trimActiveCacheOverflow() {
	var victims []*convEntry
	e.cacheMu.Lock()
	for e.activeLRU.Len() > e.cacheLimit {
		back := e.activeLRU.Back()
		if back == nil {
			break
		}
		cand := back.Value.(*convEntry)
		e.activeLRU.Remove(back)
		cand.lruElem = nil
		victims = append(victims, cand)
	}
	e.cacheMu.Unlock()

	var busy []*convEntry
	for _, v := range victims {
		if v.writeMu.TryLock() {
			if len(v.liveEvents) == 0 {
				e.evictEntryResourcesLocked(v, false)
			} else {
				busy = append(busy, v)
			}
			v.writeMu.Unlock()
		} else {
			busy = append(busy, v)
		}
	}
	if len(busy) > 0 {
		e.cacheMu.Lock()
		for _, b := range busy {
			if b.lruElem == nil && !b.deleted {
				b.lruElem = e.activeLRU.PushBack(b)
			}
		}
		e.cacheMu.Unlock()
	}
}

func (e *Engine) evictEntryResourcesLocked(ce *convEntry, closing bool) {
	if ce.eventFile != nil {
		_ = ce.eventFile.Sync()
		_ = ce.eventFile.Close()
		ce.eventFile = nil
	}
	if ce.packWriter != nil {
		_ = ce.packWriter.Sync()
		_ = ce.packWriter.Close()
		ce.packWriter = nil
	}
	if closing || len(ce.liveEvents) == 0 {
		if ce.idx != nil {
			if ce.dirtyIndex || closing {
				e.ioSem <- struct{}{}
				_ = WriteRoundsIdxFile(ce.dir, ce.idx, false)
				<-e.ioSem
				ce.dirtyIndex = false
			}
			ce.idx = nil
		}
		if ce.dirtyManifest {
			e.ioSem <- struct{}{}
			_ = writeManifestLocked(ce, false)
			<-e.ioSem
			ce.dirtyManifest = false
		}
	}
}
