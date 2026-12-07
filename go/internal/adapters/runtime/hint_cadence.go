package runtime

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// The native hint_cadence.rs file and bounds. hints.json is shared with
// native on one root, so its bytes match serde_json's for a BTreeMap:
// compact, keys sorted.
const (
	HintsFile         = "hints.json"
	hintMaxPlaces     = 256
	hintReadLimit     = 64 * 1024
	hintDirectoryMode = 0o700
)

// HintDueToday is native hint_cadence::due_today: whether hint is due at
// place on UTC day (days since the Unix epoch), recording it as shown when
// it is. Only today's records are kept. Best effort throughout: unreadable
// state shows the hint, a failed write only shows it again, and past
// hintMaxPlaces places the hint shows unrecorded.
func HintDueToday(globalDir, hint, place string, day uint64) bool {
	path := filepath.Join(globalDir, HintsFile)
	shown := readShownHints(path)
	for name, places := range shown {
		for at, shownOn := range places {
			if shownOn != day {
				delete(places, at)
			}
		}
		if len(places) == 0 {
			delete(shown, name)
		}
	}
	places := shown[hint]
	if _, ok := places[place]; ok {
		return false
	}
	if len(places) < hintMaxPlaces {
		if places == nil {
			places = map[string]uint64{}
			shown[hint] = places
		}
		places[place] = day
		var body bytes.Buffer
		encoder := json.NewEncoder(&body)
		encoder.SetEscapeHTML(false)
		if encoder.Encode(shown) == nil && os.MkdirAll(globalDir, hintDirectoryMode) == nil {
			_ = replacePrivateFile(path, bytes.TrimSuffix(body.Bytes(), []byte("\n")))
		}
	}
	return true
}

func readShownHints(path string) map[string]map[string]uint64 {
	empty := map[string]map[string]uint64{}
	file, err := sys.OpenReadOnlyNoFollow(path)
	if err != nil {
		return empty
	}
	defer file.Close()
	// Native bounded_file::read_no_follow refuses anything but a regular
	// file before reading it.
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return empty
	}
	data, err := io.ReadAll(io.LimitReader(file, hintReadLimit+1))
	if err != nil || len(data) > hintReadLimit {
		return empty
	}
	var shown map[string]map[string]uint64
	if json.Unmarshal(data, &shown) != nil || shown == nil {
		return empty
	}
	for _, places := range shown {
		if places == nil {
			// serde refuses a null map, which discards the whole document.
			return empty
		}
	}
	return shown
}
