package netstorage

import (
	"slices"
	"sort"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

// EdgeSamplesFilter allows skipping the unpacking of data blocks, which cannot contain
// the first (or the last) sample on any of the lookbehind windows (t-Window ... t] for t in Timestamps.
//
// It is intended for rollup functions such as first_over_time() and last_over_time(),
// which need only a single sample per lookbehind window.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/7375
type EdgeSamplesFilter struct {
	// Timestamps are the timestamps the rollup function is calculated at. They must be sorted.
	Timestamps []int64

	// Window is the lookbehind window for every timestamp.
	Window int64

	// First must be set if the first sample per window is needed. Otherwise the last sample is needed.
	First bool

	// DropStaleNaNs must be set if the caller ignores Prometheus staleness markers.
	//
	// In this case the series is unpacked in full if the selected blocks contain staleness markers,
	// since the needed sample may be located in the skipped blocks.
	DropStaleNaNs bool
}

// appendNeededBlockRefs appends brs, which may contain the needed samples, to dst and returns the result.
func (esf *EdgeSamplesFilter) appendNeededBlockRefs(dst, brs []blockRef, tbf *tmpBlocksFile) []blockRef {
	trs := make([]storage.TimeRange, len(brs))
	for i, br := range brs {
		brReal := tbf.MustReadBlockRefAt(br.partRef, br.addr)
		trs[i] = brReal.TimeRange()
	}
	needed := esf.getNeededTimeRanges(trs, storage.GetDedupInterval())
	for i, br := range brs {
		if intersectsTimeRanges(needed, trs[i]) {
			dst = append(dst, br)
		}
	}
	return dst
}

// getNeededTimeRanges returns sorted non-overlapping time ranges, which are guaranteed to contain
// the needed sample for every lookbehind window, given the time ranges for the series blocks at trs.
//
// The returned time ranges are aligned to dedupInterval, so the deduplication over the samples
// on these time ranges gives the same result as the deduplication over all the series samples.
func (esf *EdgeSamplesFilter) getNeededTimeRanges(trs []storage.TimeRange, dedupInterval int64) []storage.TimeRange {
	// Every block contains samples at MinTimestamp and at MaxTimestamp.
	knownTimestamps := make([]int64, 0, 2*len(trs))
	for _, tr := range trs {
		knownTimestamps = append(knownTimestamps, tr.MinTimestamp, tr.MaxTimestamp)
	}
	slices.Sort(knownTimestamps)

	// Deduplication leaves the last sample on every (k*d-d ... k*d] interval.
	// Disabled deduplication is equivalent to d=1.
	d := max(dedupInterval, 1)

	var needed []storage.TimeRange
	n := 0
	for _, t := range esf.Timestamps {
		// The lookbehind window is [start ... t]
		start := t - esf.Window + 1

		// Fall back to all the dedup intervals touched by the lookbehind window
		// if there are no known samples, which could narrow it down.
		minTimestamp := alignUp(start, d) - d + 1
		maxTimestamp := alignUp(t, d)

		if esf.First {
			// Find the first known sample, which is guaranteed to be followed by a sample
			// with timestamp >= start after the deduplication.
			minKnown := start
			if minKnown != minTimestamp {
				minKnown = alignUp(start, d) + 1
			}
			for n < len(knownTimestamps) && knownTimestamps[n] < minKnown {
				n++
			}
			if n < len(knownTimestamps) {
				maxTimestamp = min(maxTimestamp, alignUp(knownTimestamps[n], d))
			}
		} else {
			// Find the last known sample, which is guaranteed to leave a sample
			// with timestamp <= t after the deduplication.
			maxKnown := t
			if maxKnown != maxTimestamp {
				maxKnown = maxTimestamp - d
			}
			for n < len(knownTimestamps) && knownTimestamps[n] <= maxKnown {
				n++
			}
			if n > 0 {
				minTimestamp = max(minTimestamp, alignUp(knownTimestamps[n-1], d)-d+1)
			}
		}

		// minTimestamp and maxTimestamp do not decrease with t, so it is enough to compare to the last time range.
		if len(needed) > 0 && minTimestamp <= needed[len(needed)-1].MaxTimestamp {
			needed[len(needed)-1].MaxTimestamp = max(needed[len(needed)-1].MaxTimestamp, maxTimestamp)
			continue
		}
		needed = append(needed, storage.TimeRange{
			MinTimestamp: minTimestamp,
			MaxTimestamp: maxTimestamp,
		})
	}
	return needed
}

// intersectsTimeRanges returns true if tr intersects with at least one of the sorted non-overlapping trs.
func intersectsTimeRanges(trs []storage.TimeRange, tr storage.TimeRange) bool {
	n := sort.Search(len(trs), func(i int) bool {
		return trs[i].MaxTimestamp >= tr.MinTimestamp
	})
	return n < len(trs) && trs[n].MinTimestamp <= tr.MaxTimestamp
}

// alignUp returns the smallest multiple of d, which is bigger or equal to x.
func alignUp(x, d int64) int64 {
	r := x % d
	if r > 0 {
		return x + d - r
	}
	return x - r
}
