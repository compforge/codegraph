package evaluation_test

import (
	"encoding/json"
	"os"
	"testing"
)

func writeJSON(t *testing.T, name string, v any) {
	t.Helper()
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, append(data, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
}
