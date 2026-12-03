package github

import (
	"encoding/json"
	"testing"
)

func TestChecks(t *testing.T) {
	for raw, want := range map[string]Checks{
		`[]`: NoChecks,
		`[{"status":"COMPLETED","conclusion":"SUCCESS"},{"state":"SUCCESS"}]`: Passing,
		`[{"status":"COMPLETED","conclusion":"SKIPPED"}]`:                     Passing,
		`[{"status":"IN_PROGRESS","conclusion":""},{"state":"SUCCESS"}]`:      Pending,
		`[{"state":"PENDING"}]`: Pending,
		`[{"status":"IN_PROGRESS"},{"status":"COMPLETED","conclusion":"FAILURE"}]`: Failing,
		`[{"state":"ERROR"}]`: Failing,
	} {
		var p PR
		if err := json.Unmarshal([]byte(`{"statusCheckRollup":`+raw+`}`), &p); err != nil {
			t.Fatal(err)
		}
		if got := p.Checks(); got != want {
			t.Errorf("%s: got %d, want %d", raw, got, want)
		}
	}
}
