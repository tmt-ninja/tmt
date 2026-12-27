package colabschema

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestShellActionsFollowTheSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("../../../extensions/tmt-colab/contracts/vectors/shell-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []struct {
			Name        string
			Document    any
			Action      *string
			Body        fieldsMap
			Attribution fieldsMap
			Valid       bool
			Expected    any
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&v); err != nil || len(v.Cases) == 0 {
		t.Fatal(err)
	}
	normal := func(x any) any {
		b, _ := json.Marshal(x)
		var out any
		json.Unmarshal(b, &out)
		return out
	}
	for _, c := range v.Cases {
		before := normal(c.Document)
		var got any
		var err error
		if c.Action == nil {
			if !validShellMetadata(c.Document) {
				err = ErrInvalid
			}
			got = c.Document
		} else {
			body := c.Body
			if body == nil {
				body = fieldsMap{}
			}
			got, err = applyShell(c.Document, *c.Action, body, c.Attribution)
		}
		if (err == nil) != c.Valid {
			t.Errorf("%s: valid=%v err=%v", c.Name, c.Valid, err)
			continue
		}
		if c.Expected != nil && !reflect.DeepEqual(normal(got), normal(c.Expected)) {
			t.Errorf("%s:\n got %v\nwant %v", c.Name, normal(got), normal(c.Expected))
		}
		if !reflect.DeepEqual(normal(c.Document), before) {
			t.Errorf("%s: base changed", c.Name)
		}
	}
}
