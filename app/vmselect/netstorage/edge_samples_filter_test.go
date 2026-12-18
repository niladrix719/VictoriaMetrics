package netstorage

import (
	"math/rand"
	"reflect"
	"slices"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/storage"
)

func TestEdgeSamplesFilterGetNeededTimeRanges(t *testing.T) {
	f := func(esf *EdgeSamplesFilter, trs []storage.TimeRange, dedupInterval int64, neededExpected []storage.TimeRange) {
		t.Helper()
		needed := esf.getNeededTimeRanges(trs, dedupInterval)
		if !reflect.DeepEqual(needed, neededExpected) {
			t.Fatalf("unexpected needed time ranges\ngot\n%v\nwant\n%v", needed, neededExpected)
		}
	}
	trs := []storage.TimeRange{
		{MinTimestamp: 10, MaxTimestamp: 19},
		{MinTimestamp: 20, MaxTimestamp: 29},
		{MinTimestamp: 30, MaxTimestamp: 39},
		{MinTimestamp: 40, MaxTimestamp: 49},
	}

	// The last sample on a big window is located in the last block
	esf := &EdgeSamplesFilter{Timestamps: []int64{100}, Window: 1000}
	f(esf, trs, 0, []storage.TimeRange{{MinTimestamp: 49, MaxTimestamp: 100}})

	// The first sample on a big window is located in the first block
	esf = &EdgeSamplesFilter{Timestamps: []int64{100}, Window: 1000, First: true}
	f(esf, trs, 0, []storage.TimeRange{{MinTimestamp: -899, MaxTimestamp: 10}})

	// Multiple points
	esf = &EdgeSamplesFilter{Timestamps: []int64{25, 45}, Window: 1000}
	f(esf, trs, 0, []storage.TimeRange{{MinTimestamp: 20, MaxTimestamp: 25}, {MinTimestamp: 40, MaxTimestamp: 45}})

	// The whole window is needed if it has no known samples
	esf = &EdgeSamplesFilter{Timestamps: []int64{35}, Window: 3}
	f(esf, trs, 0, []storage.TimeRange{{MinTimestamp: 33, MaxTimestamp: 35}})

	// Time ranges are aligned to dedup interval
	esf = &EdgeSamplesFilter{Timestamps: []int64{100}, Window: 1000}
	f(esf, trs, 15, []storage.TimeRange{{MinTimestamp: 46, MaxTimestamp: 105}})
	esf = &EdgeSamplesFilter{Timestamps: []int64{100}, Window: 1000, First: true}
	f(esf, trs, 15, []storage.TimeRange{{MinTimestamp: -899, MaxTimestamp: 15}})
}

// TestEdgeSamplesFilterConsistency verifies that the first and the last sample per window do not change
// when the blocks outside the needed time ranges are dropped.
func TestEdgeSamplesFilterConsistency(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	blocksTotal, blocksNeeded := 0, 0
	for range 20000 {
		// Generate blocks with samples. Blocks may overlap and may contain duplicate samples.
		var blocks [][]int64
		for range 1 + r.Intn(8) {
			var block []int64
			ts := int64(r.Intn(300))
			for range 1 + r.Intn(10) {
				ts += int64(1 + r.Intn(15))
				block = append(block, ts)
			}
			blocks = append(blocks, block)
		}
		dedupInterval := int64(0)
		if r.Intn(2) == 0 {
			dedupInterval = int64(1 + r.Intn(40))
		}
		esf := &EdgeSamplesFilter{
			Window: int64(1 + r.Intn(300)),
			First:  r.Intn(2) == 0,
		}
		ts := int64(r.Intn(100))
		for range 1 + r.Intn(5) {
			ts += int64(1 + r.Intn(100))
			esf.Timestamps = append(esf.Timestamps, ts)
		}
		maxTimestamp := esf.Timestamps[len(esf.Timestamps)-1]

		trs := make([]storage.TimeRange, len(blocks))
		for i, block := range blocks {
			trs[i] = storage.TimeRange{MinTimestamp: block[0], MaxTimestamp: block[len(block)-1]}
		}
		needed := esf.getNeededTimeRanges(trs, dedupInterval)
		var blocksFiltered [][]int64
		for i, block := range blocks {
			if intersectsTimeRanges(needed, trs[i]) {
				blocksFiltered = append(blocksFiltered, block)
			}
		}
		blocksTotal += len(blocks)
		blocksNeeded += len(blocksFiltered)

		// edgeSamples mimics mergeSortBlocks() followed by rollupConfig.Do() for first_over_time() and last_over_time()
		edgeSamples := func(blocks [][]int64) []int64 {
			var timestamps []int64
			for _, block := range blocks {
				for _, ts := range block {
					// Samples outside the requested time range are dropped during the unpacking
					if ts <= maxTimestamp {
						timestamps = append(timestamps, ts)
					}
				}
			}
			slices.Sort(timestamps)
			if len(timestamps) > 0 {
				timestamps, _ = storage.DeduplicateSamples(timestamps, make([]float64, len(timestamps)), dedupInterval)
			}
			var result []int64
			for _, t := range esf.Timestamps {
				edge := int64(-1)
				for _, ts := range timestamps {
					if ts <= t-esf.Window || ts > t {
						continue
					}
					edge = ts
					if esf.First {
						break
					}
				}
				result = append(result, edge)
			}
			return result
		}
		resultExpected := edgeSamples(blocks)
		result := edgeSamples(blocksFiltered)
		if !reflect.DeepEqual(result, resultExpected) {
			t.Fatalf("unexpected result for esf=%+v, dedupInterval=%d, blocks=%v, needed=%v\ngot\n%v\nwant\n%v",
				esf, dedupInterval, blocks, needed, result, resultExpected)
		}
	}
	if blocksNeeded*2 > blocksTotal {
		t.Fatalf("too many blocks are needed: %d out of %d", blocksNeeded, blocksTotal)
	}
}
