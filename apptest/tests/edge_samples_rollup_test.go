package tests

import (
	"fmt"
	"testing"
	"time"

	"github.com/VictoriaMetrics/VictoriaMetrics/apptest"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/decimal"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/prompb"
)

// TestSingleEdgeSamplesRollup verifies that rollup functions, which need only the first or the last sample
// on the lookbehind window, return correct results without unpacking all the samples on the window.
//
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/7375
func TestSingleEdgeSamplesRollup(t *testing.T) {
	tc := apptest.NewTestCase(t)
	defer tc.Stop()

	sut := tc.MustStartDefaultVmsingle()

	// Write a sample per day for January, February and March.
	// Monthly partitions guarantee that every series consists of at least 3 blocks.
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	var samples, samplesWithStaleNaNs []prompb.Sample
	for i := range 31 + 29 + 31 {
		ts := start.AddDate(0, 0, i)
		s := prompb.Sample{Value: float64(i + 1), Timestamp: ts.UnixMilli()}
		samples = append(samples, s)
		if ts.Month() != time.January {
			// The last block contains only staleness markers.
			if ts.Month() == time.March {
				s.Value = decimal.StaleNaN
			}
			samplesWithStaleNaNs = append(samplesWithStaleNaNs, s)
		}
	}
	// The first block starts with a staleness marker.
	samplesWithStaleNaNs[0].Value = decimal.StaleNaN
	firstTimestamp := float64(start.Unix())
	lastTimestamp := float64(start.AddDate(0, 0, 90).Unix())

	sut.PrometheusAPIV1Write(t, prompb.WriteRequest{
		Timeseries: []prompb.TimeSeries{
			{Labels: []prompb.Label{{Name: "__name__", Value: "metric"}}, Samples: samples},
			{Labels: []prompb.Label{{Name: "__name__", Value: "metric_with_stale_nans"}}, Samples: samplesWithStaleNaNs},
		},
	}, apptest.QueryOpts{})
	sut.ForceFlush(t)

	f := func(query string, valueExpected float64, samplesExpected int) {
		t.Helper()
		got := sut.PrometheusAPIV1Query(t, query, apptest.QueryOpts{
			Time:  "2024-06-01T00:00:00Z",
			Trace: "1",
		})
		if len(got.Data.Result) != 1 {
			t.Fatalf("unexpected number of series returned from %q; got %d; want 1", query, len(got.Data.Result))
		}
		if value := got.Data.Result[0].Sample.Value; value != valueExpected {
			t.Fatalf("unexpected value returned from %q; got %v; want %v", query, value, valueExpected)
		}
		// Make sure the result is calculated from the expected number of unpacked samples.
		msg := fmt.Sprintf("series=1, samples=%d", samplesExpected)
		if got.Trace.Contains(msg) != 1 {
			t.Fatalf("cannot find %q in the trace for %q: %s", msg, query, got.Trace)
		}
	}

	// Only the first or the last block must be unpacked.
	f(`first_over_time(metric[1y])`, 1, 31)
	f(`tfirst_over_time(metric[1y])`, firstTimestamp, 31)
	f(`last_over_time(metric[1y])`, 91, 31)
	f(`tlast_over_time(metric[1y])`, lastTimestamp, 31)
	f(`timestamp(metric[1y])`, lastTimestamp, 31)
	f(`default_rollup(metric[1y])`, 91, 31)
	f(`max(last_over_time(metric[1y]))`, 91, 31)

	// Other rollup functions need all the samples.
	f(`max_over_time(metric[1y])`, 91, 91)

	// All the 60 samples must be unpacked if the first or the last block contains staleness markers,
	// since the needed sample may be located in the skipped blocks.
	f(`first_over_time(metric_with_stale_nans[1y])`, 33, 60)
	f(`last_over_time(metric_with_stale_nans[1y])`, 60, 60)
}
