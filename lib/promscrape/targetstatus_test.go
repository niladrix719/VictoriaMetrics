package promscrape

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

func TestWriteActiveTargetsJSON(t *testing.T) {
	tsm := newTargetStatusMap()
	tsm.Register(&scrapeWork{
		Config: &ScrapeWork{
			jobNameOriginal: "foo",
			OriginalLabels: newCompressedLabels(promutil.NewLabelsFromMap(map[string]string{
				"__address__": "host1:80",
			})),
		},
	})
	tsm.Register(&scrapeWork{
		Config: &ScrapeWork{
			jobNameOriginal: "bar",
			OriginalLabels: newCompressedLabels(promutil.NewLabelsFromMap(map[string]string{
				"__address__": "host2:80",
			})),
		},
	})

	type activeTarget struct {
		DiscoveredLabels map[string]string `json:"discoveredLabels"`
		ScrapePool       string            `json:"scrapePool"`
	}
	f := func(scrapePoolFilter string, exp []activeTarget) {
		t.Helper()
		b := &bytes.Buffer{}
		tsm.WriteActiveTargetsJSON(b, scrapePoolFilter)

		var got []activeTarget
		if err := json.Unmarshal(b.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, exp) {
			t.Fatalf("unexpected response; \ngot\n %s; \nwant\n %s", got, exp)
		}
	}

	f("", []activeTarget{
		{ScrapePool: "foo", DiscoveredLabels: map[string]string{"__address__": "host1:80"}},
		{ScrapePool: "bar", DiscoveredLabels: map[string]string{"__address__": "host2:80"}},
	})
	f("foo", []activeTarget{
		{ScrapePool: "foo", DiscoveredLabels: map[string]string{"__address__": "host1:80"}},
	})
	f("bar", []activeTarget{
		{ScrapePool: "bar", DiscoveredLabels: map[string]string{"__address__": "host2:80"}},
	})
	f("unknown", []activeTarget{})
}

func TestRegisterDroppedTargetsLabels(t *testing.T) {
	dtm := &droppedTargets{
		m: make(map[uint64]droppedTarget),
	}
	getOriginalLabels := func() *compressedLabels {
		t.Helper()
		if len(dtm.m) != 1 {
			t.Fatalf("unexpected number of dropped targets; got %d; want 1", len(dtm.m))
		}
		for _, dt := range dtm.m {
			return dt.originalLabels
		}
		return nil
	}

	dtm.RegisterLabels(promutil.MustNewLabelsFromString(`{up="1",__meta_kubernetes_pod_annotation_foo="1"}`), nil, targetDropReasonRelabeling, nil)
	cls := getOriginalLabels()

	// the same labels must re-use already compressed labels and update the drop reason
	dtm.RegisterLabels(promutil.MustNewLabelsFromString(`{__meta_kubernetes_pod_annotation_foo="1",up="1"}`), nil, targetDropReasonSharding, []int{1})
	if got := getOriginalLabels(); got != cls {
		t.Fatalf("unexpected compression of unchanged labels")
	}
	for _, dt := range dtm.m {
		if dt.dropReason != targetDropReasonSharding || !reflect.DeepEqual(dt.clusterMemberNums, []int{1}) {
			t.Fatalf("unexpected dropped target: reason=%q, clusterMemberNums=%v", dt.dropReason, dt.clusterMemberNums)
		}
	}

	// changed annotation must replace the original labels for the same target
	dtm.RegisterLabels(promutil.MustNewLabelsFromString(`{up="1",__meta_kubernetes_pod_annotation_foo="2"}`), nil, targetDropReasonRelabeling, nil)
	if got := getOriginalLabels(); got == cls {
		t.Fatalf("original labels must be updated after annotation change")
	}
	var bb bytes.Buffer
	getOriginalLabels().writeJSON(&bb)
	if want := `{"__meta_kubernetes_pod_annotation_foo":"2","up":"1"}`; bb.String() != want {
		t.Fatalf("unexpected original labels; got %s; want %s", bb.String(), want)
	}
	if n := dtm.getTotalTargets(); n != 1 {
		t.Fatalf("unexpected total targets; got %d; want 1", n)
	}

	// nil labels are ignored, since they are passed when -promscrape.dropOriginalLabels is set
	dtm.RegisterLabels(nil, nil, targetDropReasonRelabeling, nil)
	if n := dtm.getTotalTargets(); n != 1 {
		t.Fatalf("unexpected total targets; got %d; want 1", n)
	}
}

func TestRegisterDroppedTargetsLabelsLimit(t *testing.T) {
	defer func(n int) { *maxDroppedTargets = n }(*maxDroppedTargets)
	*maxDroppedTargets = 2

	dtm := &droppedTargets{
		m: make(map[uint64]droppedTarget),
	}
	register := func(s string) uint64 {
		t.Helper()
		labels := promutil.MustNewLabelsFromString(s)
		dtm.RegisterLabels(labels, nil, targetDropReasonRelabeling, nil)
		key, _ := getLabelsHashes(labels.GetLabels())
		return key
	}
	hasTarget := func(key uint64) bool {
		_, ok := dtm.m[key]
		return ok
	}

	keyA := register(`{up="a"}`)
	keyB := register(`{up="b"}`)

	// new target must be skipped when the limit is reached and there are no stale targets
	keyC := register(`{up="c"}`)
	register(`{up="c"}`)
	if hasTarget(keyC) || !hasTarget(keyA) || !hasTarget(keyB) {
		t.Fatalf("unexpected dropped targets after reaching the limit: %v", dtm.m)
	}
	if n := dtm.getTotalTargets(); n <= *maxDroppedTargets {
		t.Fatalf("total targets must exceed the limit in order to show the warning; got %d", n)
	}

	// re-registered target must stay, while the stale target must be replaced with the new target
	e := dtm.m[keyA]
	e.lastSeen = 1
	dtm.m[keyA] = e
	dtm.nextStaleCleanup = 0
	register(`{up="b"}`)
	register(`{up="c"}`)
	if hasTarget(keyA) || !hasTarget(keyB) || !hasTarget(keyC) {
		t.Fatalf("stale dropped target must be replaced with the new one: %v", dtm.m)
	}
}

func TestRegisterDroppedTargets(t *testing.T) {
	type opts struct {
		toRegister       []*promutil.Labels
		wantTotalTargets int
	}
	f := func(opts opts) {
		t.Helper()
		dtm := &droppedTargets{
			m: make(map[uint64]droppedTarget),
		}

		for _, originalLabels := range opts.toRegister {
			dtm.Register(newCompressedLabels(originalLabels), nil, targetDropReasonRelabeling, nil)
		}
		got := dtm.getTotalTargets()
		if got != opts.wantTotalTargets {
			t.Fatalf("unexpected total targets: (-%d;+%d)", opts.wantTotalTargets, got)
		}
	}

	// duplicate annotations
	f(opts{
		toRegister: []*promutil.Labels{
			promutil.MustNewLabelsFromString(`{up="1",__meta_kubernetes_endpoints_annotation_updated="123"}`),
			promutil.MustNewLabelsFromString(`{up="1",__meta_kubernetes_endpoints_annotation_updated="125"}`),
			promutil.MustNewLabelsFromString(`{up="1",__meta_docker_annotation_some="5"}`),
		},
		wantTotalTargets: 2,
	})
	// collision with missing annotation
	f(opts{
		toRegister: []*promutil.Labels{
			promutil.MustNewLabelsFromString(`{up="1",pod="vmagent-0"}`),
			promutil.MustNewLabelsFromString(`{up="1",pod="vmagent-0",__meta_kubernetes_endpoints_annotation_updated="125"}`),
			promutil.MustNewLabelsFromString(`{up="1",__meta_docker_annotation_some="5"}`),
		},
		wantTotalTargets: 2,
	})

}

func Test_targetStatus_GetSizeFromLastScrape_RoundUp(t *testing.T) {
	// the formula is: (N + 1023) / 1024, to avoid using `math` and doing type conversion.
	f := func(n int, expect string) {
		t.Helper()

		ts := &targetStatus{
			scrapeResponseSize: n,
		}
		result := ts.getSizeFromLastScrape()
		if expect != result {
			t.Fatalf("unexpected result; got %s; want %s", result, expect)
		}
	}

	f(0, "never scraped")
	f(1, "1B")
	f(1023, "1023B")
	f(1024, "1KiB")
	f(1025, "2KiB")
	f(1024*1024, "1024KiB")
	f(1024*1024+1, "1025KiB")
	f(1024*1024+1023, "1025KiB")

	f(1024*1024*1024, "1048576KiB")
}
