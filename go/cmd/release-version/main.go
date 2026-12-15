// Command release-version is a private stdin/stdout tool for release checkouts.
package main

import (
	"bytes"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"
)

const inputLimit = 64 << 20

func main() {
	out, err := run(os.Args[1:], os.Stdin)
	if err == nil {
		_, err = os.Stdout.Write(out)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, in io.Reader) ([]byte, error) {
	source, err := io.ReadAll(io.LimitReader(in, inputLimit+1))
	if err != nil {
		return nil, err
	}
	if len(source) > inputLimit {
		return nil, errors.New("TOML input exceeds limit")
	}
	if !utf8.Valid(source) {
		return nil, errors.New("invalid UTF-8 in TOML input")
	}
	parse := len(args) == 1 && args[0] == "parse"
	if !parse && (len(args) != 4 || args[0] != "edit") {
		return nil, errors.New("usage: release-version parse | edit <package|workspace.package> <old> <new>; TOML on stdin")
	}
	// Validate the entire document, including duplicate declarations and
	// conflicting table definitions, before selecting any source span.
	source = bytes.TrimPrefix(source, []byte("\xef\xbb\xbf"))
	var doc map[string]any
	if err := toml.Unmarshal(source, &doc); err != nil {
		return nil, err
	}
	if parse {
		out, err := json.Marshal(doc, json.Deterministic(true))
		if err != nil {
			return nil, err
		}
		return out, nil
	}
	if args[1] != "package" && args[1] != "workspace.package" {
		return nil, errors.New("Unsupported Cargo version section")
	}
	path := strings.Split(args[1]+".version", ".")
	// An array of packages in Cargo.lock is never an editable manifest.
	var target any = doc
	for _, key := range path {
		table, _ := target.(map[string]any)
		target = table[key]
	}
	if target == nil {
		return nil, errors.New("Missing Cargo version declaration")
	}
	if target != args[2] {
		return nil, errors.New("Cargo version differs from captured source")
	}
	return editVersion(source, path, args[2], args[3])
}

// Keys are decoded components: a quoted "workspace.package" is one key.
func keys(n *unstable.Node) []string {
	var path []string
	for it := n.Key(); it.Next(); {
		path = append(path, string(it.Node().Data))
	}
	return path
}

func findValue(n *unstable.Node, path []string) *unstable.Node {
	key := keys(n)
	if len(key) > len(path) || !slices.Equal(key, path[:len(key)]) {
		return nil
	}
	value := n.Value()
	if len(key) == len(path) {
		return value
	}
	if value.Kind == unstable.InlineTable {
		for it := value.Children(); it.Next(); {
			if match := findValue(it.Node(), path[len(key):]); match != nil {
				return match
			}
		}
	}
	return nil
}

func editVersion(source []byte, path []string, old, next string) ([]byte, error) {
	// Match toml_edit's document line endings, retaining comments and whitespace.
	source = bytes.ReplaceAll(source, []byte("\r\n"), []byte("\n"))
	var parser unstable.Parser
	parser.Reset(source)
	var table []string
	for parser.NextExpression() {
		n := parser.Expression()
		switch n.Kind {
		case unstable.Table, unstable.ArrayTable:
			table = keys(n)
		case unstable.KeyValue:
			if len(table) >= len(path) || !slices.Equal(table, path[:len(table)]) {
				continue
			}
			value := findValue(n, path[len(table):])
			if value == nil {
				continue
			}
			if value.Kind != unstable.String || string(value.Data) != old {
				return nil, errors.New("Cargo version differs from captured source")
			}
			quoted, err := json.Marshal(next)
			if err != nil {
				return nil, err
			}
			start := value.Raw.Offset
			out := append(source[:start:start], quoted...)
			out = append(out, source[start+value.Raw.Length:]...)
			last := bytes.TrimSpace(out[bytes.LastIndexByte(out, '\n')+1:])
			if len(last) != 0 && last[0] != '#' {
				out = append(out, '\n')
			}
			return out, nil
		}
	}
	if err := parser.Error(); err != nil {
		return nil, err
	}
	return nil, errors.New("Missing Cargo version declaration")
}
