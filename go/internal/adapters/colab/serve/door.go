package serve

import (
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Door is a display snapshot. Remote remains responsible for authorization.
type Door struct {
	State   string
	Origin  string
	Machine string
	Devices *int
}

var addressPattern = regexp.MustCompile(`^(https?://[a-zA-Z0-9.:\[\]-]+)/r/[a-z0-9]+$`)

type remote struct {
	program  string
	stop     func() bool
	deadline time.Time
}

func (r remote) query(dst any, args ...string) error {
	args = append([]string{"remote"}, args...)
	out, err := invoke.Run(invoke.Request{Program: r.program, Args: args, Deadline: r.deadline, MaxStreamBytes: 64 << 10}, r.stop)
	if err != nil {
		return err
	}
	if !out.Status.Success() {
		return errors.New("Remote command failed")
	}
	return json.Unmarshal(out.Stdout, dst)
}

// Connect only starts an owned child on an explicit negative status. An
// unavailable status may mean an older Remote already occupies the door.
func (s *Server) Connect(core string, stop func() bool) (Door, error) {
	s.core = core
	d := Door{State: "unavailable"}
	r := remote{core, stop, time.Now().Add(5 * time.Second)}
	hub := s.isHub()
	var status struct {
		Running      *bool
		Hub          bool
		Origin, Path string
	}
	if err := r.query(&status, "status", "--json"); err != nil || status.Running == nil {
		return d, hubDoor(hub, d)
	}
	if hub && *status.Running && !status.Hub {
		return d, errors.New("Remote already runs without --hub. Stop it with tmt remote stop, then start the hub again")
	}
	if *status.Running {
		if !addressPattern.MatchString(status.Origin+status.Path) || !strings.HasPrefix(status.Path, "/r/") {
			return d, hubDoor(hub, d)
		}
		d.State, d.Origin = "attached", status.Origin
	} else {
		deadline := time.Now().Add(15 * time.Second)
		args := []string{"remote", "serve", "--json"}
		if hub {
			args = append(args, "--hub")
		}
		ch, err := invoke.StartLineChannel(invoke.LineChannelOptions{CloseInput: true, Program: core, Args: args, Deadline: deadline, MaxFrameBytes: 16384}, stop)
		if err != nil {
			if err.Cleanup == invoke.CleanupUnconfirmed {
				return d, err
			}
			return d, hubDoor(hub, d)
		}
		cleanup := func() error {
			if _, live := ch.Pid(); live {
				if _, failure := ch.Terminate(time.Now().Add(3 * time.Second)); failure != nil {
					return failure
				}
			}
			return nil
		}
		line, failure := ch.Receive(deadline, stop)
		if failure != nil {
			if failure.Cleanup == invoke.CleanupUnconfirmed {
				return d, failure
			}
			return d, errors.Join(hubDoor(hub, d), cleanup())
		}
		var ready struct{ State, Address string }
		if json.Unmarshal(line, &ready) != nil || ready.State != "ready" {
			return d, errors.Join(hubDoor(hub, d), cleanup())
		}
		parts := addressPattern.FindStringSubmatch(ready.Address)
		if parts == nil {
			return d, errors.Join(hubDoor(hub, d), cleanup())
		}
		s.doorCleanup = cleanup
		d.State, d.Origin = "started", parts[1]
	}
	r.deadline = time.Now().Add(5 * time.Second)
	d.Devices = r.pairing()
	return d, nil
}

// hubDoor is why a hub does not start without its door. Any other serve goes on
// alone, as its pages are also there for this machine's agents.
func hubDoor(hub bool, d Door) error {
	if !hub || d.Origin != "" {
		return nil
	}
	return errors.New("the hub's Remote did not start; run tmt remote serve --foreground --hub with the same options to see why")
}

// A missing page or malformed row makes pairing unknown. In particular it
// cannot justify reporting that the user has no paired devices.
func (r remote) pairing() *int {
	count := 0
	var members []string
	if !r.walk("", func(row map[string]json.RawMessage) bool {
		id, ok := identifier(row["memberId"])
		if !ok {
			return false
		}
		if string(row["revokedAtMs"]) == "null" {
			members = append(members, id)
			return true
		}
		var at uint64
		return json.Unmarshal(row["revokedAtMs"], &at) == nil
	}) {
		return nil
	}
	for _, member := range members {
		if !r.walk(member, func(row map[string]json.RawMessage) bool {
			if _, ok := identifier(row["clientId"]); !ok {
				return false
			}
			var revoked *bool
			if json.Unmarshal(row["revoked"], &revoked) != nil || revoked == nil {
				return false
			}
			if !*revoked {
				count++
			}
			return true
		}) {
			return nil
		}
	}
	return &count
}
func identifier(raw json.RawMessage) (string, bool) {
	var id string
	err := json.Unmarshal(raw, &id)
	return id, err == nil && id != "" && !strings.HasPrefix(id, "-") && !strings.ContainsRune(id, 0)
}
func (r remote) walk(member string, visit func(map[string]json.RawMessage) bool) bool {
	args := []string{"members"}
	key := "members"
	if member != "" {
		args = append(args, "machines", member)
		key = "machines"
	}
	args = append(args, "--json", "--limit", "10")
	seen := map[string]bool{}
	cursor := ""
	for len(seen) < 100 && time.Now().Before(r.deadline) {
		words := args
		if cursor != "" {
			words = append(words, "--cursor="+cursor)
		}
		var reply map[string]json.RawMessage
		if r.query(&reply, words...) != nil {
			return false
		}
		if member != "" {
			if id, ok := identifier(reply["memberId"]); !ok || id != member {
				return false
			}
		}
		var rows []map[string]json.RawMessage
		if json.Unmarshal(reply[key], &rows) != nil || rows == nil || len(rows) > 10 {
			return false
		}
		for _, row := range rows {
			if !visit(row) {
				return false
			}
		}
		next := reply["nextCursor"]
		if string(next) == "null" {
			return true
		}
		if json.Unmarshal(next, &cursor) != nil || cursor == "" || seen[cursor] {
			return false
		}
		seen[cursor] = true
	}
	return false
}

// CreationDoor observes a link without starting a door or reading Remote state.
func CreationDoor(core string, stop func() bool) Door {
	r := remote{core, stop, time.Now().Add(5 * time.Second)}
	origin, _, machine := r.machine()
	if origin == "" {
		return Door{}
	}
	r.deadline = time.Now().Add(5 * time.Second)
	return Door{State: "attached", Origin: origin, Machine: machine, Devices: r.pairing()}
}

func (r remote) machine() (string, string, string) {
	var raw json.RawMessage
	var status struct {
		Running bool   `json:"running"`
		Origin  string `json:"origin"`
		Path    string `json:"path"`
		Machine string `json:"machineId"`
	}
	if r.query(&raw, "status", "--machine", "--json") != nil || strict(raw, &status) != nil || !status.Running || !colabmodel.ValidGeneratedID(status.Machine) || !mountPath.MatchString(status.Path+"/x/colab/") {
		return "", "", ""
	}
	port, err := strconv.ParseUint(strings.TrimPrefix(status.Origin, "http://127.0.0.1:"), 10, 16)
	if err != nil || port == 0 || status.Origin != "http://127.0.0.1:"+strconv.FormatUint(port, 10) {
		return "", "", ""
	}
	return status.Origin, status.Path, status.Machine
}

// Launch delegates the browser handoff to Remote. Never print its reply or
// retry a launch that may already have reached the platform opener.
func Launch(core string, stop func() bool, target string) error {
	r := remote{core, stop, time.Now().Add(15 * time.Second)}
	var answer struct {
		Version     int
		Link, State string
		Opened      bool
	}
	if err := r.query(&answer, "launch", target, "--open"); err != nil {
		return err
	}
	if answer.Version != 1 || answer.Link == "" || !answer.Opened || answer.State != "opened" {
		return ErrUnavailable
	}
	return nil
}

// ResourceBase binds relative page links to the running Remote mount.
func ResourceBase(core string, stop func() bool) (string, error) {
	origin, path, _ := (remote{core, stop, time.Now().Add(5 * time.Second)}).machine()
	if origin == "" {
		return "", ErrNotServing
	}
	return origin + path + "/x/colab/", nil
}
