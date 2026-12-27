package control

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type offers struct {
	id, link string
	requests []map[string]string
	err      error
}

const loopback = "http://127.0.0.1:7654"

func (o *offers) Status(context.Context, Projection) (map[string]jsontext.Value, error) {
	return map[string]jsontext.Value{"origin": jsontext.Value(`"` + loopback + `"`)}, nil
}
func (o *offers) Request(_ context.Context, q any) (map[string]jsontext.Value, error) {
	o.requests = append(o.requests, q.(map[string]string))
	id, _ := json.Marshal(o.id)
	link, _ := json.Marshal(o.link)
	return map[string]jsontext.Value{"offerId": id, "link": link}, o.err
}
func TestOpenSuppressionNeverCreatesAnOffer(t *testing.T) {
	c := &offers{}
	for _, options := range []OpenOptions{{Open: true, NoOpen: true}, {Setting: true}, {Setting: true, Terminal: true, JSON: true}, {Terminal: true}, {Terminal: true, Setting: true, Agent: true}, {Terminal: true, Setting: true, CI: true}, {Terminal: true, Setting: true, Linux: true}, {Terminal: true, Setting: true, SSH: true}} {
		options.Launch = func(string) error { t.Fatal("launched"); return nil }
		r, err := OpenPage(t.Context(), c, "/p/abcd", options)
		if err != nil || r.State != "skipped" || r.Link != loopback+"/p/abcd" {
			t.Error(r, err)
		}
	}
	r, err := OpenPage(t.Context(), c, "/read/abcd", OpenOptions{Open: true})
	if err != nil || r.State != "no-opener" || len(c.requests) != 0 {
		t.Error(r, err)
	}
}
func TestOpenKeepsSecretsPrivateAndCancelsOnlyTheMatchingOffer(t *testing.T) {
	for _, mode := range []string{"success", "failure", "busy", "foreign", "invalid-code", "unsupported", "error"} {
		t.Run(mode, func(t *testing.T) {
			secret := strings.ReplaceAll(remoteprotocol.PairingCodeText([16]byte{42}), "-", "")
			c := &offers{id: remoteprotocol.NewID(), link: loopback + "/remote/pair#auto=" + secret}
			switch mode {
			case "busy":
				c.err = remoteprotocol.NewError("REMOTE_PAIRING_BUSY", secret)
			case "unsupported":
				c.err = remoteprotocol.NewError("REMOTE_CONTROL_UNSUPPORTED", secret)
			case "error":
				c.err = remoteprotocol.NewError("other", secret)
			case "foreign":
				c.link = "https://outside/remote/pair#auto=" + secret
			case "invalid-code":
				c.link += "x"
			}
			calls := 0
			r, err := OpenPage(t.Context(), c, "/page/W-7", OpenOptions{Open: true, JSON: true, Launch: func(link string) error {
				calls++
				want := c.link
				if mode == "busy" {
					want = loopback + "/page/W-7"
				}
				if link != want {
					t.Error("wrong target")
				}
				if mode == "failure" {
					return errors.New("opener failed")
				}
				return nil
			}})
			wire, _ := json.Marshal(r)
			if strings.Contains(string(wire), secret) || err != nil && strings.Contains(err.Error(), secret) {
				t.Fatal("private code escaped")
			}
			launched := mode == "busy" || mode == "success" || mode == "failure"
			if (err == nil) != launched || calls > 1 || (calls == 1) != launched || r.Opened != (mode == "success" || mode == "busy") {
				t.Error(r, err, calls)
			}
			cancel := mode == "failure" || mode == "foreign" || mode == "invalid-code"
			if len(c.requests) == 0 || c.requests[0]["op"] != "auto-pair" || c.requests[0]["target"] != "/page/W-7" || cancel != (len(c.requests) == 2) || cancel && (c.requests[1]["op"] != "auto-cancel" || c.requests[1]["offerId"] != c.id) {
				t.Error("incorrect offer lifecycle")
			}
		})
	}
}
