package remotecmd

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (c command) ownerStream(ctx context.Context) error {
	id := ""
	if c.name != "pair" {
		id = c.words[0]
	}
	stream, err := c.client.Begin(ctx, c.name, id)
	if err != nil {
		return err
	}
	defer stream.Close()
	if c.name == "pair" {
		return c.pair(stream)
	}
	return c.approval(stream, id)
}

func (c command) prompt(s *control.Conversation, prompt string) (string, bool, error) {
	if !c.json {
		if err := process.WriteQuestion(os.Stdin, c.stderr, prompt); err != nil {
			return "", false, err
		}
	}
	return s.AnswerLine(os.Stdin)
}

func approved(line string, machine bool) bool {
	if machine {
		var answer fields
		return json.Unmarshal([]byte(line), &answer) == nil && len(answer) == 1 && answer.text("op") == "confirm"
	}
	return yes(line)
}
func yes(line string) bool { v := strings.TrimSpace(line); return v == "y" || v == "yes" }

func (c command) approval(s *control.Conversation, id string) error {
	for {
		raw, err := s.Next()
		if err != nil {
			return err
		}
		event := fields(raw)
		if c.json {
			if err := writeJSON(c.out, event); err != nil {
				return err
			}
		}
		if event.text("event") != "held" {
			if c.json {
				return nil
			}
			state := event.text("state")
			if state == "" {
				state = "uncertain"
			}
			return c.detail("OPERATION", field("state", state), field("operation", id))
		}
		if !c.json {
			if err := c.detail("HELD MESSAGE", field("device", event.text("deviceName")), field("source", event.text("clientId")), field("recipient", event.text("recipientId")), field("message", event.text("message"))); err != nil {
				return err
			}
		}
		line, ready, err := c.prompt(s, "Send this frozen message? [y/N] ")
		if err != nil {
			return err
		}
		if ready {
			if err := s.Answer(approved(line, c.json), nil); err != nil {
				return err
			}
		}
	}
}

func (c command) pair(s *control.Conversation) error {
	var name string
	answered := false
	for {
		raw, err := s.Next()
		if err != nil {
			return err
		}
		e := fields(raw)
		kind := e.text("event")
		if kind == "candidate" {
			if !answered {
				c.policy.ExpiresAtMs, err = expiry(c.flags["expires"], uint64(time.Now().UnixMilli()))
				if err != nil {
					return err
				}
			}
			if c.policy.Name != nil {
				e["proposedName"] = e["name"]
				e["name"], err = json.Marshal(*c.policy.Name)
				if err != nil {
					return err
				}
			}
			name = e.text("name")
		}
		if kind == "candidate" || kind == "ended" && e.text("reason") == "paired" {
			e["expiresAtMs"], err = json.Marshal(c.policy.ExpiresAtMs)
			if err != nil {
				return err
			}
			if kind == "ended" {
				e["name"], err = json.Marshal(name)
				if err != nil {
					return err
				}
			}
		}
		if c.json {
			if err := writeJSON(c.out, e); err != nil {
				return err
			}
		}
		switch kind {
		case "offer":
			if !c.json {
				if err := c.offer(e); err != nil {
					return err
				}
			}
		case "candidate":
			if !c.json {
				var words []string
				if json.Unmarshal(e["words"], &words) != nil || len(words) != 4 {
					return inputError("Invalid pairing words.")
				}
				if err := c.detail("DEVICE", field("kind", e.text("kind")), field("origin", e.text("origin")), field("name", name), field("words", strings.Join(words, " ")), field("grant", c.grantRow())); err != nil {
					return err
				}
			}
			if !answered {
				answered = true
				if err := c.answerPair(s); err != nil {
					return err
				}
			}
		case "ended":
			reason := e.text("reason")
			if reason != "paired" {
				if reason == "" {
					reason = "ended"
				}
				return remoteprotocol.NewError("REMOTE_PAIRING_ENDED", pairingEnded(reason))
			}
			if c.json {
				return nil
			}
			return clistyle.WriteSuccess(c.out, c.terminal(), c.pairResult(name, e.text("memberId")))
		}
	}
}

func pairingEnded(reason string) string {
	why, known := map[string]string{
		"replaced":          "another pairing took its place",
		"cancelled":         "it was cancelled",
		"expired":           "nobody finished it within 10 minutes",
		"too-many-failures": "a wrong code was entered too often",
		"failed":            "Remote could not store the device",
	}[reason]
	if !known {
		why = reason
	}
	return "No device was paired: " + why + ". To start again, run tmt remote pair."
}

func (c *command) answerPair(s *control.Conversation) error {
	line, ready, err := c.prompt(s, "Trust this device if the words match? [y/N] ")
	if err != nil || !ready {
		return err
	}
	trust := yes(line) || strings.TrimSpace(line) == "confirm"
	if trust && !c.json && !c.policy.Talk {
		line, ready, err = c.prompt(s, "Also allow this device to send to agents? [y/N] ")
		if err != nil || !ready {
			return err
		}
		c.policy.Talk = yes(line)
	}
	return s.Answer(trust, &c.policy)
}

func (c command) offer(e fields) error {
	loaded := remotestore.ReadSettingsOrDefault(c.root)
	link, code := e.text("link"), e.text("code")
	origin, fragment, ok := strings.Cut(link, "/remote/pair#")
	if _, err := remoteprotocol.ParsePairingCode(code); err != nil || !ok || !remoteprotocol.ValidDoorOrigin(origin) || fragment != strings.ReplaceAll(code, "-", "") {
		return inputError("Invalid pairing link.")
	}
	rows := []clistyle.DetailField{field("link", link), field("code", code), field("expires", "in 10 minutes")}
	o := c.opening(loaded.Open())
	var openErr error
	if o.Launch != nil {
		openErr = o.Launch(link)
		if openErr == nil {
			rows = append(rows, field("open", "opened in your browser"))
		}
	}
	if err := c.detail("PAIR A DEVICE", rows...); err != nil {
		return err
	}
	if err := c.warnSettings(loaded); err != nil {
		return err
	}
	if openErr != nil {
		return clistyle.WriteWarning(c.stderr, clistyle.OutputTerminal(c.stderr, false, nil), "Could not open the browser ("+openErr.Error()+"); use the link above", "")
	}
	return nil
}

func (c command) grantRow() string {
	expiry := "no expiry"
	if v := c.flags["expires"]; v != "never" {
		expiry = "expires in " + v
	}
	if !c.policy.Talk {
		return "Read only · " + expiry
	}
	agents, mode := "all agents", "direct"
	if n := len(c.policy.Agents); n != 0 {
		agents = fmt.Sprintf("%d agent", n)
		if n > 1 {
			agents += "s"
		}
	}
	if c.policy.Hold {
		mode = "held"
	}
	return "Read and send · " + agents + " · " + mode + " · " + expiry
}

func (c command) pairResult(name, member string) string {
	if c.policy.Talk {
		suffix := ""
		if c.policy.Hold {
			suffix = " · held"
		}
		return "Paired " + name + ". It can send to agents" + suffix + "."
	}
	prefix := "Paired " + name + " as read only. "
	if member != "" {
		return prefix + "To allow sending: tmt remote members sending '" + strings.ReplaceAll(member, "'", "'\\''") + "' on"
	}
	return prefix + "Run tmt remote members to find its member ID, then tmt remote members sending <member-id> on."
}
