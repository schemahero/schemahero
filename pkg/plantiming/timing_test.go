package plantiming

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestReportMergesPluginMetrics(t *testing.T) {
	recorder := New()
	recorder.Merge(map[string]Metric{"mysql.metadata.tables": {Count: 1, TotalNS: 7, MaxNS: 7, Items: 100}})
	recorder.Merge(map[string]Metric{"mysql.metadata.tables": {Count: 2, TotalNS: 11, MaxNS: 6, Items: 150}})

	var output bytes.Buffer
	recorder.Write(&output, false)
	payload, ok := strings.CutPrefix(output.String(), "schemahero-timings ")
	if !ok {
		t.Fatalf("missing report prefix: %q", output.String())
	}
	var report struct {
		Version int
		Success bool
		Phases  map[string]Metric
	}
	if err := json.Unmarshal([]byte(payload), &report); err != nil {
		t.Fatal(err)
	}
	want := Metric{Count: 3, TotalNS: 18, MaxNS: 7, Items: 250}
	if report.Version != 1 || report.Success || report.Phases["mysql.metadata.tables"] != want {
		t.Fatalf("unexpected report: %+v", report)
	}
}
