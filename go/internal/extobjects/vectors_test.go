package extobjects

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
)

// vectors are the native crate's decode and encode outcomes (testdata
// provenance in its source field).
type section struct {
	Seeds []struct {
		Name   string          `json:"name"`
		Body   string          `json:"body"`
		Expect json.RawMessage `json:"expect"`
	} `json:"seeds"`
	Mutations [][]json.RawMessage `json:"mutations"`
}

type vectors struct {
	Frames section `json:"frames"`
	Sync   section `json:"sync"`
	Codec  []struct {
		Name   string          `json:"name"`
		Body   string          `json:"body"`
		Expect json.RawMessage `json:"expect"`
	} `json:"codec"`
	IDs     map[string][]struct{ Text, Canonical, Error string } `json:"ids"`
	Lengths []struct {
		Announced uint32          `json:"announced"`
		Version   uint8           `json:"version"`
		Plain     json.RawMessage `json:"plain"`
		Versioned json.RawMessage `json:"versioned"`
	} `json:"lengths"`
}

func readVectors(t *testing.T) vectors {
	t.Helper()
	data, err := os.ReadFile("testdata/frames-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// outcome is Decode then Encode as the vectors spell it: "ok", the canonical
// text, or the error class.
func outcome(body []byte, sync bool) (string, string) {
	var encoded []byte
	var err error
	if sync {
		var frame *SyncFrame
		if frame, err = DecodeSync(body); err == nil {
			encoded, err = EncodeSync(frame)
		} else {
			return err.(ErrorClass).Name(), ""
		}
	} else {
		var frame Frame
		if frame, err = Decode(body); err == nil {
			encoded, err = Encode(frame)
		} else {
			return err.(ErrorClass).Name(), ""
		}
	}
	if err != nil {
		return "encode " + err.Error(), ""
	}
	if string(encoded[4:]) == string(body) {
		return "ok", ""
	}
	return "canonical", string(encoded[4:])
}

func checkOutcome(t *testing.T, name string, body []byte, expect json.RawMessage, sync bool) {
	t.Helper()
	got, canonical := outcome(body, sync)
	var want string
	if err := json.Unmarshal(expect, &want); err != nil {
		var c struct{ Canonical string }
		if json.Unmarshal(expect, &c) != nil {
			t.Fatalf("%s: bad expectation %s", name, expect)
		}
		if got != "canonical" || canonical != c.Canonical {
			t.Errorf("%s: got %s %q, native re-encodes to %q\n  body %s", name, got, canonical, c.Canonical, body)
		}
		return
	}
	if got != want {
		t.Errorf("%s: got %s, native %s\n  body %.300s", name, got, want, body)
	}
}

func TestNativeFrameSeedsAndMutations(t *testing.T) {
	checkSection(t, readVectors(t).Frames, false)
}

func TestNativeSyncSeedsAndMutations(t *testing.T) {
	checkSection(t, readVectors(t).Sync, true)
}

func checkSection(t *testing.T, v section, sync bool) {
	seeds := make([]*node, len(v.Seeds))
	for i, seed := range v.Seeds {
		checkOutcome(t, seed.Name, []byte(seed.Body), seed.Expect, sync)
		root, err := strictValue([]byte(seed.Body), V3FrameBytes)
		if err != nil {
			t.Fatalf("seed %s: %v", seed.Name, err)
		}
		seeds[i] = root
	}
	for _, row := range v.Mutations {
		if len(row) == 6 {
			// An intended divergence: the native verdict stays recorded, and
			// Go's is asserted (row[5].go).
			var d struct{ Go, Decision string }
			json.Unmarshal(row[5], &d)
			if d.Go == "" || d.Decision == "" {
				t.Fatalf("divergence row without a Go verdict and decision: %s", row[5])
			}
			row = append(row[:4:4], json.RawMessage(strconv.Quote(d.Go)))
		}
		var seed int
		var path, op string
		json.Unmarshal(row[0], &seed)
		json.Unmarshal(row[1], &path)
		json.Unmarshal(row[2], &op)
		body := mutate(t, seeds[seed], path, op, row[3])
		checkOutcome(t, v.Seeds[seed].Name+": "+op+" "+path+" "+string(row[3]), body, row[4], sync)
	}
	t.Logf("%d seeds, %d mutations", len(v.Seeds), len(v.Mutations))
}

func TestNativeStrictAdmissionAndBounds(t *testing.T) {
	v := readVectors(t)
	for _, row := range v.Codec {
		body, err := base64.RawURLEncoding.DecodeString(row.Body)
		if err != nil {
			t.Fatal(err)
		}
		checkOutcome(t, row.Name, body, row.Expect, false)
	}
	for _, row := range v.Lengths {
		var prefix [4]byte
		prefix[0], prefix[1], prefix[2], prefix[3] = byte(row.Announced>>24), byte(row.Announced>>16), byte(row.Announced>>8), byte(row.Announced)
		plain, err := DecodeLength(prefix)
		if got := lengthOutcome(plain, err); got != strings.Trim(string(row.Plain), `"`) {
			t.Errorf("length %d = %s, native %s", row.Announced, got, row.Plain)
		}
		versioned, err := DecodeLengthForVersion(prefix, row.Version)
		if got := lengthOutcome(versioned, err); got != strings.Trim(string(row.Versioned), `"`) {
			t.Errorf("length %d v%d = %s, native %s", row.Announced, row.Version, got, row.Versioned)
		}
	}
	parsers := map[string]func(string) (string, error){
		"uuid":    func(s string) (string, error) { v, err := ParseUuid4(s); return v.String(), err },
		"counter": func(s string) (string, error) { v, err := ParseCounter(s); return v.String(), err },
		"bytes32": func(s string) (string, error) { v, err := ParseBytes32(s); return v.String(), err },
		"sha256":  func(s string) (string, error) { v, err := ParseSha256Hex(s); return v.String(), err },
		"chunk":   func(s string) (string, error) { v, err := ParseChunk(s); return v.String(), err },
		"policy":  func(s string) (string, error) { v, err := ParsePolicy(s); return v.String(), err },
	}
	for kind, rows := range v.IDs {
		for _, row := range rows {
			got, err := parsers[kind](row.Text)
			switch {
			case row.Error != "" && (err == nil || err.(ErrorClass).Name() != row.Error):
				t.Errorf("%s %q = %q %v, native %s", kind, row.Text, got, err, row.Error)
			case row.Error == "" && (err != nil || got != row.Canonical):
				t.Errorf("%s %q = %q %v, native %q", kind, row.Text, got, err, row.Canonical)
			}
		}
	}
}

func lengthOutcome(n int, err error) string {
	if err != nil {
		return err.(ErrorClass).Name()
	}
	return strconv.Itoa(n)
}

// mutate applies one vector mutation to a copy of a seed and serializes it
// compactly in member order, as the generator's serde_json (preserve_order)
// does.
func mutate(t *testing.T, seed *node, path, op string, value json.RawMessage) []byte {
	t.Helper()
	root := cloneNode(seed)
	steps := []string{}
	if path != "" {
		steps = strings.Split(path, ".")
	}
	parent, target := (*node)(nil), root
	last := ""
	for _, step := range steps {
		parent, last = target, step
		target = child(t, target, step)
	}
	switch op {
	case "drop":
		for i, m := range parent.members {
			if m.name == last {
				parent.members = append(parent.members[:i], parent.members[i+1:]...)
				break
			}
		}
	case "extra":
		target.members = append(target.members, member{name: "extra", val: &node{kind: '0', text: "1"}})
	case "set":
		replacement, err := strictValue(value, FrameBytes)
		if err != nil {
			// Vector values such as -1 or 1.0 are not admissible bodies; keep
			// their token text.
			replacement = &node{kind: '0', text: string(value)}
		}
		*target = *replacement
	default:
		t.Fatalf("unknown op %s", op)
	}
	return []byte(serialize(root))
}

func child(t *testing.T, n *node, step string) *node {
	if n.kind == '[' {
		i, _ := strconv.Atoi(step)
		return n.items[i]
	}
	for _, m := range n.members {
		if m.name == step {
			return m.val
		}
	}
	t.Fatalf("no member %s", step)
	return nil
}

func cloneNode(n *node) *node {
	c := *n
	c.members = make([]member, len(n.members))
	for i, m := range n.members {
		c.members[i] = member{name: m.name, lone: m.lone, val: cloneNode(m.val)}
	}
	c.items = make([]*node, len(n.items))
	for i, item := range n.items {
		c.items[i] = cloneNode(item)
	}
	return &c
}

func serialize(n *node) string {
	switch n.kind {
	case '{':
		parts := make([]string, len(n.members))
		for i, m := range n.members {
			parts[i] = string(appendSerdeString(nil, m.name)) + ":" + serialize(m.val)
		}
		return "{" + strings.Join(parts, ",") + "}"
	case '[':
		parts := make([]string, len(n.items))
		for i, item := range n.items {
			parts[i] = serialize(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case '"':
		return strconv.Quote(n.text)
	}
	return n.text
}
