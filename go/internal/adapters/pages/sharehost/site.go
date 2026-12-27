// Package sharehost uploads a Colab share service to a Worker that a person made
// at Cloudflare, and shuts it down. It runs a fixed version of Cloudflare's own
// tool, Wrangler, with a token that opens this one Worker and no domain.
package sharehost

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	ErrHost   = errors.New("a hosted share service has a name of its own below a domain")
	ErrWorker = errors.New("the folder does not hold a built share Worker")
)

const (
	configFile  = "wrangler.json"
	secretFile  = "secrets.json"
	workerFiles = "worker"
	appFiles    = "app"
	bundleBytes = 64 << 20 // the most that Cloudflare takes
)

// Site is one hosted service as Cloudflare is told of it.
type Site struct {
	Host         string
	Closed       bool
	Registration uint64 // of the computer that has the key
	// Team and Audience name the Access application that stands before it. The
	// Worker answers nobody without them.
	Team, Audience string
	// Door is the empty Worker that stands there first. It has no page, and no
	// place to keep one.
	Door bool
	// Proof is a value that only the last upload knows. The empty Worker says it
	// to this computer, so that the name is known to lead to this Worker.
	Proof string
}

// Entrants are who may enter. Cloudflare keeps them as secrets of the Worker: a
// person's address stands in no configuration.
type Entrants struct{ Person, Owner string }

// Secrets are what a deployment changes, by name. What it does not name stays.
func Secrets(key string, who *Entrants) map[string]string {
	secrets := map[string]string{}
	if key != "" {
		hash := sha256.Sum256([]byte(key))
		secrets["OWNER_SHA256"] = hex.EncodeToString(hash[:])
	}
	if who != nil {
		secrets["ACCESS_PERSON"], secrets["ACCESS_OWNER"] = who.Person, who.Owner
	}
	return secrets
}

var (
	teamHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.cloudflareaccess\.com$`)
	audience = regexp.MustCompile(`^[a-f0-9]{64}$`)
	client   = regexp.MustCompile(`^[a-f0-9]{32}\.access$`)
	person   = regexp.MustCompile(`^[^\s@]+@[^\s@]+$`)
)

// Team reads the team's name or address, as Cloudflare shows it.
func Team(text string) (string, bool) {
	host := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(text), "https://"), "/")
	if !strings.Contains(host, ".") {
		host += ".cloudflareaccess.com"
	}
	return host, teamHost.MatchString(host)
}

func Audience(text string) bool { return audience.MatchString(text) }
func Client(text string) bool   { return client.MatchString(text) }
func Person(text string) bool   { return person.MatchString(text) }

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.){2,}[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// Host reads the host that a person gives, also as an address. It is a name below
// a domain of theirs: never the domain itself, and none of Cloudflare's.
func Host(text string) (string, error) {
	host := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(text), "https://"), "/")
	if !hostName.MatchString(host) || len(host) > 253 || strings.HasSuffix(host, ".workers.dev") || strings.HasSuffix(host, ".pages.dev") {
		return "", ErrHost
	}
	return host, nil
}

// Worker is the name of the Worker at Cloudflare.
func (s Site) Worker() string {
	name := "tmt-" + strings.ReplaceAll(s.Host, ".", "-")
	return strings.TrimRight(name[:min(len(name), 63)], "-")
}

type object = map[string]any

// config is all that Wrangler is told. Nothing of a visit is logged, and no
// preview of a version is reachable. It names no route or domain: Wrangler then
// leaves the one that the person made as it is.
func (s Site) config() object {
	closed := "false"
	if s.Closed {
		closed = "true"
	}
	site := object{
		"name":               s.Worker(),
		"main":               workerFiles + "/worker.mjs",
		"compatibility_date": "2026-12-01",
		"workers_dev":        false,
		"preview_urls":       false,
		"send_metrics":       false,
		"upload_source_maps": false,
		"logpush":            false,
		"observability": object{
			"enabled": false,
			"logs":    object{"enabled": false, "invocation_logs": false, "persist": false, "destinations": []string{}},
			"traces":  object{"enabled": false, "persist": false, "destinations": []string{}},
		},
		"tail_consumers":           []string{},
		"streaming_tail_consumers": []string{},
		"vars":                     object{"HOST": s.Host, "CLOSED": closed, "REGISTRATION": strconv.FormatUint(s.Registration, 10), "ACCESS_TEAM": s.Team, "ACCESS_AUD": s.Audience},
		"assets":                   object{"directory": appFiles, "binding": "ASSETS", "run_worker_first": true, "html_handling": "none"},
		"durable_objects": object{
			"bindings": []object{{"name": "PAGE", "class_name": "Page"}, {"name": "INDEX", "class_name": "Index"}},
			// Otherwise a page that is open goes on with the old settings for minutes.
			"code_update_strategy": object{"mode": "immediate"},
		},
		"migrations": []object{{"tag": "v1", "new_sqlite_classes": []string{"Page", "Index"}}},
		"ratelimits": []object{{"name": "GATE", "namespace_id": "8980", "simple": object{"limit": 300, "period": 60}}},
	}
	if s.Door {
		site["main"] = workerFiles + "/door.mjs"
		for _, name := range []string{"assets", "durable_objects", "migrations", "ratelimits"} {
			delete(site, name)
		}
		site["vars"].(object)["PROOF"] = s.Proof
	}
	return site
}

// Bundle puts the built Worker and the browser app into dir, in place of what is
// there. Cut off, it leaves what was there or nothing, and can be done again.
func Bundle(dir string, worker fs.FS, app map[string][]byte) error {
	next := dir + ".new"
	if err := os.RemoveAll(next); err != nil {
		return err
	}
	defer os.RemoveAll(next)
	if err := os.MkdirAll(next, 0700); err != nil {
		return err
	}
	left := int64(bundleBytes)
	if err := copyWorker(filepath.Join(next, workerFiles), worker, &left); err != nil {
		return err
	}
	for _, name := range []string{"worker.mjs", "door.mjs", "access.mjs", "page.wasm", "wasm_exec.js"} {
		if info, err := os.Stat(filepath.Join(next, workerFiles, name)); err != nil || !info.Mode().IsRegular() {
			return errors.Join(ErrWorker, err)
		}
	}
	for name, raw := range app {
		target := filepath.Join(next, appFiles, filepath.FromSlash(name))
		if left -= int64(len(raw)); left < 0 || !filepath.IsLocal(filepath.FromSlash(name)) {
			return ErrWorker
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(target, raw, 0600); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(next, dir)
}

// Bundled reports whether dir holds a bundle.
func Bundled(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, workerFiles, "worker.mjs"))
	return err == nil
}

// copyWorker takes the program, and nothing else that the folder may hold.
func copyWorker(to string, from fs.FS, left *int64) error {
	return fs.WalkDir(from, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(to, filepath.FromSlash(name))
		if d.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if !slices.Contains([]string{".mjs", ".js", ".wasm"}, filepath.Ext(name)) {
			return nil
		}
		if !d.Type().IsRegular() {
			return ErrWorker
		}
		raw, err := fs.ReadFile(from, name)
		if err != nil {
			return err
		}
		if *left -= int64(len(raw)); *left < 0 {
			return ErrWorker
		}
		return os.WriteFile(target, raw, 0600)
	})
}

// configure writes what Wrangler reads. The secrets have a file of their own,
// which done takes away again.
func (s Site) configure(dir string, secrets map[string]string) (done func() error, err error) {
	raw, err := json.MarshalIndent(s.config(), "", "  ")
	if err != nil {
		return nil, err
	}
	if err = os.WriteFile(filepath.Join(dir, configFile), raw, 0600); err != nil {
		return nil, err
	}
	secret := filepath.Join(dir, secretFile)
	done = func() error {
		if err := os.Remove(secret); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if len(secrets) == 0 {
		return done, done()
	}
	raw, err = json.Marshal(secrets)
	if err != nil {
		return nil, err
	}
	return done, os.WriteFile(secret, raw, 0600)
}

// size is Wrangler's line on what it uploads.
func size(out []byte) string {
	for line := range bytes.Lines(out) {
		if _, rest, ok := strings.Cut(string(line), "Total Upload: "); ok {
			rest, _, _ = strings.Cut(rest, " / ")
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
