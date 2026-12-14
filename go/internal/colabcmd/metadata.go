package colabcmd

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

func (c *command) structured(ctx context.Context, id, revision, kind, action string, body, receipt object) error {
	if !colabmodel.ValidGeneratedID(id) {
		return colabstore.ErrInvalid
	}
	operation := newID()
	out, err := serve.Edit(ctx, c.root, c.exe, id, operation, func(v *page.View) (colabdecoder.ContentEdit, error) {
		if revision != "" && v.Revision != revision {
			return colabdecoder.ContentEdit{}, colabstore.ErrConflict
		}
		if kind == "blocks" {
			blocks, _ := v.Content["blocks"].(object)
			if err := resolveBlockOps(id, blocks, body["ops"].([]any)); err != nil {
				return colabdecoder.ContentEdit{}, err
			}
		}
		return colabdecoder.ContentEdit{Structured: object{"kind": kind, "action": action, "body": body}}, nil
	})
	if err != nil {
		return err
	}
	receipt["operationId"], receipt["pageId"], receipt["revision"], receipt["changed"] = operation, id, out.Revision, out.Status == "committed"
	return c.print(receipt)
}

func (c *command) metadata(ctx context.Context, verb, id string, args []string) error {
	kind, action := verb, "page."+verb
	body := object{}
	revision := ""
	if i := slices.Index(args, "--expected-revision"); i >= 0 {
		if i+1 >= len(args) || args[i+1] == "" {
			return colabstore.ErrInvalid
		}
		revision = args[i+1]
		args = slices.Delete(args, i, i+2)
	}
	switch verb {
	case "title", "icon", "state":
		if len(args) != 1 {
			return colabstore.ErrInvalid
		}
		body[verb] = strings.TrimSpace(args[0])
		if verb == "state" {
			kind = "pagestate"
		}
		if verb == "icon" && args[0] == "--clear" {
			body["icon"] = nil
		}
	case "convert":
		kind = "conversion"
		if slices.Equal(args, []string{"--yes"}) {
			body["convertedAt"] = json.Number(strconv.FormatInt(time.Now().UnixMilli(), 10))
		} else if len(args) == 2 && slices.Contains(args, "--revert") && slices.Contains(args, "--yes") {
			action = "page.revert"
		} else {
			return colabstore.ErrInvalid
		}
	case "set":
		kind = "workfields"
		for len(args) > 0 {
			flag, ok := strings.CutPrefix(args[0], "--")
			key, clear := strings.CutPrefix(flag, "clear-")
			args = args[1:]
			if _, dup := body[key]; !ok || dup || !slices.Contains([]string{"priority", "next", "blocked", "team", "owner", "agent"}, key) {
				return colabstore.ErrInvalid
			}
			if clear {
				if key == "priority" {
					return colabstore.ErrInvalid
				}
				body[key] = nil
			} else {
				if len(args) == 0 {
					return colabstore.ErrInvalid
				}
				value := strings.TrimSpace(args[0])
				if key == "owner" || key == "agent" {
					identity, err := c.identity(value)
					if err != nil {
						return err
					}
					body[key] = identity
				} else {
					body[key] = value
				}
				args = args[1:]
			}
		}
	default:
		return colabstore.ErrInvalid
	}
	return c.structured(ctx, id, revision, kind, action, body, object{})
}

func (c *command) identity(selector string) (object, error) {
	if selector == "" {
		return nil, colabstore.ErrInvalid
	}
	out, failure := invoke.Run(invoke.Request{Program: c.core, Args: []string{"identity", "show", "--json", "--", selector}, Deadline: time.Now().Add(time.Second), MaxStreamBytes: 64 << 10}, c.stop.Load)
	var result struct {
		Identity struct{ ID, Name string }
		Error    struct{ Code string }
	}
	if failure == nil && json.Unmarshal(out.Stdout, &result) == nil {
		if out.Status.Success() && colabmodel.ValidCoreID(result.Identity.ID) && result.Identity.Name != "" && (!colabmodel.ValidCoreID(selector) || selector == result.Identity.ID) {
			return object{"id": result.Identity.ID, "name": result.Identity.Name}, nil
		}
		if result.Error.Code == "NAME_NOT_FOUND" || result.Error.Code == "IDENTITY_NOT_FOUND" {
			return nil, errors.New("COLAB_QUESTION_AGENT_UNKNOWN")
		}
	}
	if colabmodel.ValidCoreID(selector) {
		return object{"id": selector, "name": selector}, nil
	}
	return nil, errors.New("COLAB_IDENTITY_UNVERIFIED")
}
