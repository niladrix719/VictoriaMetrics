package promscrape

import (
	"fmt"
	"testing"

	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promrelabel"
	"github.com/VictoriaMetrics/VictoriaMetrics/lib/promutil"
)

func BenchmarkGetScrapeWork(b *testing.B) {
	swc := &scrapeWorkConfig{
		jobName:              "job-1",
		scheme:               "http",
		metricsPath:          "/metrics",
		scrapeIntervalString: "30s",
		scrapeTimeoutString:  "10s",
	}
	target := "host1.com:1234"
	extraLabels := promutil.NewLabelsFromMap(map[string]string{
		"env":        "prod",
		"datacenter": "dc-foo",
	})
	metaLabels := promutil.NewLabelsFromMap(map[string]string{
		"__meta_foo":                         "bar",
		"__meta_kubernetes_namespace":        "default",
		"__address__":                        "foobar.com",
		"__meta_sfdfdf_dsfds_fdfdfds_fdfdfd": "true",
	})
	b.ReportAllocs()
	b.SetBytes(1)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			sw, err := swc.getScrapeWork(target, extraLabels, metaLabels)
			if err != nil {
				panic(fmt.Errorf("BUG: getScrapeWork returned non-nil error: %w", err))
			}
			if sw == nil {
				panic(fmt.Errorf("BUG: getScrapeWork returned nil ScrapeWork"))
			}
		}
	})
}

// BenchmarkGetScrapeWorkDropped measures the cost of a target dropped by relabeling.
// See https://github.com/VictoriaMetrics/VictoriaMetrics/issues/12163
func BenchmarkGetScrapeWorkDropped(b *testing.B) {
	rcs, err := promrelabel.ParseRelabelConfigsData([]byte(`
- source_labels: [__meta_kubernetes_service_name]
  regex: missing-service
  action: keep
`))
	if err != nil {
		b.Fatalf("cannot parse relabel configs: %s", err)
	}
	swc := &scrapeWorkConfig{
		jobName:              "job-1",
		scheme:               "http",
		metricsPath:          "/metrics",
		scrapeIntervalString: "30s",
		scrapeTimeoutString:  "10s",
		relabelConfigs:       rcs,
	}
	target := "10.0.0.1:8080"
	m := map[string]string{
		"__address__":                    target,
		"__meta_kubernetes_service_name": "some-service",
	}
	for i := range 50 {
		m[fmt.Sprintf("__meta_kubernetes_pod_label_name_%d", i)] = fmt.Sprintf("some-label-value-%d", i)
	}
	metaLabels := promutil.NewLabelsFromMap(m)
	b.ReportAllocs()
	b.SetBytes(1)
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			sw, err := swc.getScrapeWork(target, nil, metaLabels)
			if err != nil {
				panic(fmt.Errorf("BUG: getScrapeWork returned non-nil error: %w", err))
			}
			if sw != nil {
				panic(fmt.Errorf("BUG: getScrapeWork must drop the target"))
			}
		}
	})
}
