package colabdecoder

import (
	"encoding/json"
	"os"
	"testing"
)

func TestWorkTeamNamesMatchNativeAndBrowserVectors(t *testing.T) {
	data, err := os.ReadFile("../../../../extensions/tmt-colab/contracts/vectors/team-name-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			Name  string
			Team  any
			Valid bool
		}
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors.Cases) == 0 {
		t.Fatal("missing native and browser team vectors")
	}
	for _, row := range vectors.Cases {
		t.Run(row.Name, func(t *testing.T) {
			if got := validPageWorkField("team", row.Team); got != row.Valid {
				t.Fatalf("team admission = %t; want %t", got, row.Valid)
			}
		})
	}
}
