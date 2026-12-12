package carrier

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

const (
	testGeneration  = "7f3c1a52-9d4e-4b86-8a21-5c0e9b7d3f14"
	otherGeneration = "0b5e6d1c-2a47-4f93-b8e0-61c4d7a92f35"
)

type handshakeVectors struct {
	Accept []struct {
		Name, Head, Rest, Outcome, Reply string
	} `json:"accept"`
	Initiate []struct {
		Script, Entry, Outcome string
		Offered                []string
	} `json:"initiate"`
}

func readHandshakeVectors(t *testing.T) handshakeVectors {
	t.Helper()
	data, err := os.ReadFile("testdata/handshake-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v handshakeVectors
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// describe spells a carrier outcome as the vectors do.
func describe(link *Link, err error) string {
	if err == nil {
		return fmt.Sprintf("ok %d", link.version)
	}
	f, ok := err.(*Fault)
	if !ok {
		return err.Error()
	}
	switch f.Kind {
	case FaultHandshake:
		names := map[RefusalKind]string{RefusedHead: "head", RefusedMethod: "method", RefusedPath: "path",
			RefusedVersion: "version", RefusedStatus: "status", RefusedUnknownHeader: "unknown-header",
			RefusedDuplicateHeader: "duplicate-header", RefusedPipelined: "pipelined",
			RefusedGeneration: "generation", RefusedUnsupportedVersion: "unsupported-version"}
		switch f.Refusal.Kind {
		case RefusedMissingHeader:
			return "handshake missing:" + f.Refusal.Header
		case RefusedBadValue:
			return "handshake bad-value:" + f.Refusal.Header
		}
		return "handshake " + names[f.Refusal.Kind]
	case FaultTruncated:
		return "truncated"
	case FaultClosed:
		return "closed"
	}
	return f.Error()
}

func TestNativeHandshakeAcceptRows(t *testing.T) {
	for _, row := range readHandshakeVectors(t).Accept {
		local, peer := net.Pipe()
		var reply bytes.Buffer
		read := make(chan struct{})
		go func() {
			defer close(read)
			peer.SetReadDeadline(time.Now().Add(2 * time.Second))
			io.Copy(&reply, peer)
		}()
		link, err := AcceptHead(local, []byte(row.Head), []byte(row.Rest),
			Expect{Host: "localhost:7", Mount: "colab"}, ContractBudgets(), time.Now().Add(2*time.Second))
		if got := describe(link, err); got != row.Outcome {
			t.Errorf("%s: %s, native %s", row.Name, got, row.Outcome)
		}
		local.Close()
		<-read
		if reply.String() != row.Reply {
			t.Errorf("%s: reply %q, native %q", row.Name, reply.String(), row.Reply)
		}
	}
}

func upgradeReply(version, generation string) string {
	return "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tmt-object-channel-v1\r\n" +
		"tmt-object-channel: " + version + "\r\ntmt-object-generation: " + generation + "\r\n\r\n"
}
func legacyReply(generation string) string {
	return "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: tmt-object-channel-v1\r\n" +
		"tmt-object-generation: " + generation + "\r\n\r\n"
}
func refuseReply(generation string) string {
	return "HTTP/1.1 426 Upgrade Required\r\ntmt-object-channel-error: unsupported-version\r\n" +
		"tmt-object-generation: " + generation + "\r\nContent-Length: 0\r\n\r\n"
}

// scripts are the native generator's scripted acceptors, by name.
var scripts = map[string]func(v string) string{
	"echo version": func(v string) string {
		if v >= "3" {
			return upgradeReply(v, testGeneration)
		}
		return legacyReply(testGeneration)
	},
	"select 3": func(v string) string {
		if v >= "3" {
			return upgradeReply("3", testGeneration)
		}
		return legacyReply(testGeneration)
	},
	"select 1":           func(string) string { return upgradeReply("1", testGeneration) },
	"select above offer": func(string) string { return upgradeReply("5", testGeneration) },
	"refuse above 3": func(v string) string {
		switch {
		case v > "3":
			return refuseReply(testGeneration)
		case v == "3":
			return upgradeReply("3", testGeneration)
		}
		return legacyReply(testGeneration)
	},
	"refuse all":              func(string) string { return refuseReply(testGeneration) },
	"refuse other generation": func(string) string { return refuseReply(otherGeneration) },
	"refuse with body":        func(string) string { return refuseReply(testGeneration) + "x" },
	"refuse missing length": func(string) string {
		return strings.Replace(refuseReply(testGeneration), "Content-Length: 0\r\n", "", 1)
	},
	"other generation":   func(v string) string { return upgradeReply(v, otherGeneration) },
	"legacy reply to v3": func(string) string { return legacyReply(testGeneration) },
	"status 200": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), "101 Switching Protocols", "200 OK", 1)
	},
	"reason changed": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), "Switching Protocols", "Switching", 1)
	},
	"no reason": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), " Switching Protocols", "", 1)
	},
	"http 1.0": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), "HTTP/1.1", "HTTP/1.0", 1)
	},
	"connection upper": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), "Connection: Upgrade", "Connection: UPGRADE", 1)
	},
	"upgrade upper": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), "Upgrade: tmt", "Upgrade: TMT", 1)
	},
	"extra header": func(v string) string {
		return strings.Replace(upgradeReply(v, testGeneration), "\r\n\r\n", "\r\nX: 1\r\n\r\n", 1)
	},
	"frame after reply": func(v string) string { return upgradeReply(v, testGeneration) + "\x00\x00\x00\x02{}" },
	"garbage":           func(string) string { return "nonsense\r\n\r\n" },
	"closed":            func(string) string { return "" },
	"lf reply": func(v string) string {
		lf := strings.ReplaceAll(upgradeReply(v, testGeneration), "\r\n", "\n")
		return strings.Replace(lf, "\n\n", "\r\n\r\n", 1)
	},
}

func TestNativeHandshakeInitiateRows(t *testing.T) {
	generation, _ := extobjects.ParseUuid4(testGeneration)
	entries := map[string]func(time.Time, Opener) (*Link, error){
		"negotiate": Negotiate, "http": NegotiateHTTP, "sync": NegotiateSync}
	for _, row := range readHandshakeVectors(t).Initiate {
		script := scripts[row.Script]
		if script == nil {
			t.Fatalf("no script %q", row.Script)
		}
		var mu sync.Mutex
		var offered []string
		var wg sync.WaitGroup
		open := func() (net.Conn, Offer, error) {
			local, peer := net.Pipe()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer peer.Close()
				peer.SetDeadline(time.Now().Add(2 * time.Second))
				var head []byte
				one := make([]byte, 1)
				for !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
					if n, _ := peer.Read(one); n == 0 {
						return
					}
					head = append(head, one[0])
				}
				version := strings.SplitN(strings.SplitN(string(head), "tmt-object-channel: ", 2)[1], "\r\n", 2)[0]
				mu.Lock()
				offered = append(offered, version)
				mu.Unlock()
				peer.Write([]byte(script(version)))
				// The native acceptor holds its end briefly after replying.
				time.Sleep(100 * time.Millisecond)
			}()
			return local, Offer{Host: "localhost:7", Mount: "colab", Generation: generation}, nil
		}
		link, err := entries[row.Entry](time.Now().Add(2*time.Second), open)
		got := describe(link, err)
		if link != nil {
			link.writer.conn.Close()
		}
		wg.Wait()
		if got != row.Outcome || strings.Join(offered, ",") != strings.Join(row.Offered, ",") {
			t.Errorf("%s via %s: %s offering %v, native %s offering %v", row.Script, row.Entry, got, offered, row.Outcome, row.Offered)
		}
	}
}
