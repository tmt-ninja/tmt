package storage

// TEMPORARY probe diagnostics for #6938 (go-3/ts-unselected only, never
// poc/go): one JSON line per note into the parity reports directory when it
// exists. Nothing is written to stdout or stderr.

import (
	"encoding/json"
	"os"
)

func probeDiag(tag string, kv ...any) {
	const dir = "/parity-reports"
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return
	}
	fields := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		key, _ := kv[i].(string)
		if err, ok := kv[i+1].(error); ok && err != nil {
			fields[key] = err.Error()
			continue
		}
		fields[key] = kv[i+1]
	}
	line, err := json.Marshal(map[string]any{"pid": os.Getpid(), "args": os.Args[1:], "home": os.Getenv("TMT_HOME"), "tag": tag, "kv": fields})
	if err != nil {
		return
	}
	f, err := os.OpenFile(dir+"/go-diag.jsonl", os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()
}
