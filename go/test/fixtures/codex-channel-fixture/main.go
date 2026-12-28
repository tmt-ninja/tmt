// Model-free Codex protocol peer for the private Docker and native tests.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

type object = map[string]any

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case slices.Contains(args, "--version"):
		version, ok := os.LookupEnv("MOCK_VERSION")
		if !ok {
			version = "0.160.0"
		}
		_, err := fmt.Println("codex-cli", version)
		return err
	case slices.Contains(args, "app-server"):
		if _, fail := os.LookupEnv("MOCK_SERVER_FAILURE"); fail {
			os.Exit(1)
		}
		return serve(args)
	default:
		return foreground(args)
	}
}

func record(value object) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	file, err := os.OpenFile(os.Getenv("MOCK_CHANNEL_LOG"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o666)
	if err != nil {
		panic(err)
	}
	_, err = file.Write(append(data, '\n'))
	if err := errors.Join(err, file.Close()); err != nil {
		panic(err)
	}
}

func event(name string) {
	record(object{"event": name, "pid": os.Getpid()})
}

func flag(args []string, name string) (string, error) {
	index := slices.Index(args, name)
	if index < 0 || index+1 >= len(args) {
		return "", fmt.Errorf("missing fixture argument %s", name)
	}
	return args[index+1], nil
}

func foreground(args []string) error {
	if slices.Contains(args, "--remote") {
		socket, err := attach(args)
		if err != nil {
			return err
		}
		defer socket.CloseNow()
	}
	fmt.Print("\r\n› \r\n")
	record(object{"event": "started", "pid": os.Getpid(), "args": args})
	if _, enabled := os.LookupEnv("MOCK_DIGEST_HOOKS"); enabled && !slices.Contains(args, "--remote") {
		session := newID()
		if len(args) > 0 && args[0] == "resume" {
			index := slices.IndexFunc(args, core.ValidUUID)
			if index < 0 {
				return errors.New("missing fixture resume thread")
			}
			session = args[index]
		}
		go digestSteps(args, func() string { return session })
	}
	return readForeground()
}

func readForeground() error {
	go func() {
		reader := bufio.NewReader(os.Stdin)
		for {
			line, err := reader.ReadString('\n')
			if len(line) != 0 {
				record(object{"event": "paste", "line": strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")})
			}
			if err != nil {
				return
			}
		}
	}()
	log := os.Getenv("MOCK_CHANNEL_LOG")
	deadline := time.Now().Add(120 * time.Second)
	processed := 0
	for {
		if _, err := os.Stat(log + ".quit"); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if !time.Now().Before(deadline) {
			return errors.New("fixture lifetime expired")
		}
		data, err := os.ReadFile(log)
		if err != nil {
			return err
		}
		var rows []object
		for line := range strings.SplitSeq(string(data), "\n") {
			var row object
			if json.Unmarshal([]byte(line), &row) == nil {
				rows = append(rows, row)
			}
		}
		for _, row := range rows[min(processed, len(rows)):] {
			if row["event"] == "channel" && os.Getenv("MOCK_AUTOREPLY") == "1" {
				content, _ := row["content"].(string)
				if err := autoreply(content); err != nil {
					return err
				}
			}
		}
		processed = len(rows)
		time.Sleep(20 * time.Millisecond)
	}
}

func attach(args []string) (*websocket.Conn, error) {
	endpoint, err := flag(args, "--remote")
	if err != nil {
		return nil, err
	}
	uri, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(uri.Hostname()); uri.Scheme != "ws" || ip == nil || !ip.IsLoopback() {
		return nil, errors.New("fixture endpoint must be loopback WebSocket")
	}
	method := "thread/start"
	var params object
	if args[0] == "resume" {
		for _, flag := range []string{"-s", "--sandbox", "-a", "--ask-for-approval"} {
			if slices.Contains(args, flag) {
				return nil, errors.New("resume passed an unexpected policy option")
			}
		}
		method = "thread/resume"
		params = object{"threadId": args[len(args)-1]}
	} else {
		cwd, err := flag(args, "-C")
		if err != nil {
			return nil, err
		}
		params = object{"cwd": cwd}
	}
	token, ok := os.LookupEnv("TMT_CODEX_ENDPOINT_TOKEN")
	if !ok {
		return nil, errors.New("missing fixture endpoint token")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	socket, _, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{
		HTTPHeader: map[string][]string{"Authorization": {"Bearer " + token}},
	})
	if err != nil {
		return nil, err
	}
	if err := wsjson.Write(ctx, socket, object{"id": "attach", "method": method, "params": params}); err != nil {
		_ = socket.CloseNow()
		return nil, err
	}
	if _, _, err := socket.Read(ctx); err != nil {
		_ = socket.CloseNow()
		return nil, err
	}
	return socket, nil
}
