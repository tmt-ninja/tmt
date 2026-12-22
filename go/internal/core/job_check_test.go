package core

import (
	"encoding/json/v2"
	"os"
	"strings"
	"testing"
)

// testdata/check_answers.json is the one table of answers. Every source of a
// result must treat them as the validator does here.
func TestParseCheckResult(t *testing.T) {
	var table struct {
		Fields map[string]string `json:"fields"`
		Valid  []string          `json:"valid"`
		Bad    []struct {
			Name   string         `json:"name"`
			Answer string         `json:"answer"`
			Code   CheckErrorCode `json:"code"`
		} `json:"bad"`
	}
	data, err := os.ReadFile("testdata/check_answers.json")
	if err != nil || json.Unmarshal(data, &table) != nil || len(table.Valid) == 0 || len(table.Bad) == 0 {
		t.Fatalf("answer table: %v", err)
	}
	for _, answer := range table.Valid {
		result, failure := ParseCheckResult([]byte(answer), table.Fields)
		if failure != nil || result.Status != CheckAlert || len(result.Items) != 1 || string(result.Fields["idleSeats"]) != "1" {
			t.Errorf("valid answer %.80s = %+v, %+v", answer, result, failure)
		}
	}
	for _, bad := range table.Bad {
		result, failure := ParseCheckResult([]byte(bad.Answer), table.Fields)
		if failure == nil || failure.Code != bad.Code || result.Status != "" {
			t.Errorf("%s: %+v, %+v; want %s", bad.Name, result, failure, bad.Code)
		}
	}
	// Characters have the same room in every script, but the whole answer keeps
	// its byte limit.
	large := strings.Replace(table.Valid[0], `"items":[`, `"items":[`+strings.Repeat(`{"target":"`+strings.Repeat("閒", 300)+`","reason":"idle","suggestedAction":""},`, 19), 1)
	if _, failure := ParseCheckResult([]byte(large), table.Fields); failure == nil || !strings.Contains(failure.Message, "too large") {
		t.Errorf("an answer of %d bytes = %+v", len(large), failure)
	}
}

func TestStringFieldsCountCharacters(t *testing.T) {
	fields := map[string]string{"note": "string"}
	answer := func(count int) []byte {
		return []byte(`{"status":"ok","summary":"沒事","items":[],"fields":{"note":"` + strings.Repeat("閒", count) + `"}}`)
	}
	if _, failure := ParseCheckResult(answer(300), fields); failure != nil {
		t.Errorf("300 characters refused: %+v", failure)
	}
	if _, failure := ParseCheckResult(answer(301), fields); failure == nil {
		t.Error("301 characters accepted")
	}
	if schema := string(CheckResultSchema(fields)); !strings.Contains(schema, `"note":{"maxLength":300,"type":"string"}`) {
		t.Errorf("the schema does not state the limit: %s", schema)
	}
}
