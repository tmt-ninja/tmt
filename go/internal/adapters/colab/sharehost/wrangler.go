package sharehost

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Version is the only Wrangler that is run. Another one is a change to review.
const Version = "4.177.0"

// Login is what a person runs once to sign in. TMT never does it for them.
const Login = "npx --package=wrangler@" + Version + " -- wrangler login"

var (
	// ErrNode reports a computer without Node, or with one that is too old.
	ErrNode = errors.New("Node 22.19 or later with npx is not here")
	// ErrLogin reports that Wrangler knows no login.
	ErrLogin = errors.New("Wrangler is not signed in to Cloudflare")
	// ErrTaken reports another Worker of this name.
	ErrTaken = errors.New("the account has a Worker of this name")
	// ErrElsewhere reports that Cloudflare put the Worker at another address.
	ErrElsewhere = errors.New("the Worker is at another address")
)

// Failed is a Wrangler that ended with an error.
type Failed struct{ Text string }

func (e *Failed) Error() string { return "wrangler: " + e.Text }

// Wrangler runs the tool. Run is replaced in tests.
type Wrangler struct {
	Run func(ctx context.Context, dir string, args ...string) (out []byte, err error)
}

// quiet keeps Wrangler to what it is asked: it answers its own questions, sends
// no statistics or reports, and leaves no log. npm runs no script of a package.
var quiet = [][2]string{
	{"CI", "true"}, {"NO_COLOR", "1"},
	{"WRANGLER_SEND_METRICS", "false"}, {"WRANGLER_SEND_ERROR_REPORTS", "false"}, {"WRANGLER_WRITE_LOGS", "false"}, {"WRANGLER_HIDE_BANNER", "true"},
	{"npm_config_ignore_scripts", "true"}, {"npm_config_audit", "false"}, {"npm_config_fund", "false"}, {"npm_config_update_notifier", "false"},
}

// Installed returns a Wrangler that npx fetches when it is not here yet.
func Installed() (Wrangler, error) {
	npx, err := exec.LookPath("npx")
	if err != nil {
		return Wrangler{}, ErrNode
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return Wrangler{}, ErrNode
	}
	out, failure := invoke.Run(invoke.Request{Program: node, Args: []string{"--version"}, Deadline: time.Now().Add(10 * time.Second), MaxStreamBytes: 4 << 10}, nil)
	if failure != nil || !out.Status.Success() || !newEnough(string(out.Stdout)) {
		return Wrangler{}, ErrNode
	}
	return Wrangler{Run: func(ctx context.Context, dir string, args ...string) ([]byte, error) {
		out, failure := invoke.Run(invoke.Request{
			Program: npx, Args: append([]string{"--yes", "--package=wrangler@" + Version, "--", "wrangler"}, args...),
			Deadline: time.Now().Add(10 * time.Minute), MaxStreamBytes: 4 << 20,
			Launch: invoke.LaunchOptions{Dir: dir, Environment: invoke.Environment{Kind: invoke.InheritWith, Values: quiet}},
		}, func() bool { return ctx.Err() != nil })
		if failure != nil {
			return nil, failure
		}
		if !out.Status.Success() {
			return out.Stdout, &Failed{last(string(out.Stderr) + "\n" + string(out.Stdout))}
		}
		return out.Stdout, nil
	}}, nil
}

var nodeVersion = regexp.MustCompile(`^v(\d+)\.(\d+)\.`)

func newEnough(version string) bool {
	found := nodeVersion.FindStringSubmatch(version)
	if found == nil {
		return false
	}
	major, _ := strconv.Atoi(found[1])
	minor, _ := strconv.Atoi(found[2])
	return major > 22 || major == 22 && minor >= 19
}

// last is the end of what a program said, for a person to read.
func last(text string) string {
	lines := strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '\r' })
	text = strings.TrimSpace(strings.Join(lines[max(0, len(lines)-12):], "\n"))
	return text[max(0, len(text)-2000):]
}

// Check builds the bundle as a deployment would, and sends nothing.
func (w Wrangler) Check(ctx context.Context, dir string, s Site, secrets map[string]string) (upload string, err error) {
	done, err := s.configure(dir, secrets)
	if err != nil {
		return "", err
	}
	out, err := w.Run(ctx, dir, "deploy", "--dry-run", "--outdir", "checked", "--config", configFile, "--secrets-file", secretFile)
	return size(out), errors.Join(err, done())
}

// SignedIn reports ErrLogin without a login. Whose it is stays with Wrangler.
func (w Wrangler) SignedIn(ctx context.Context, dir string) error {
	_, err := w.Run(ctx, dir, "whoami", "--json")
	if failed := (*Failed)(nil); errors.As(err, &failed) {
		return ErrLogin
	}
	return err
}

// Free reports ErrTaken when the account has a Worker of this name, which a
// first deployment would replace. Any doubt is an error.
func (w Wrangler) Free(ctx context.Context, dir string, s Site) error {
	_, err := w.Run(ctx, dir, "deployments", "list", "--name", s.Worker(), "--json")
	if err == nil {
		return ErrTaken
	}
	if failed := (*Failed)(nil); errors.As(err, &failed) && notThere.MatchString(failed.Text) {
		return nil // This Worker does not exist on your account.
	}
	return err
}

// Deploy puts the Worker there. Cloudflare keeps the secrets that it does not name.
func (w Wrangler) Deploy(ctx context.Context, dir string, s Site, secrets map[string]string) error {
	done, err := s.configure(dir, secrets)
	if err != nil {
		return err
	}
	args := []string{"deploy", "--config", configFile}
	if len(secrets) > 0 {
		args = append(args, "--secrets-file", secretFile)
	}
	out, err := w.Run(ctx, dir, args...)
	if err = errors.Join(err, done()); err == nil && !strings.Contains(string(out), s.Host) {
		err = fmt.Errorf("%w: %s", ErrElsewhere, address(string(out)))
	}
	return err
}

// notThere are the codes for a Worker that the account does not have.
var notThere = regexp.MustCompile(`code: (10007|10090)\b`)

var deployed = regexp.MustCompile(`https://[a-z0-9.-]+\.workers\.dev`)

func address(out string) string { return deployed.FindString(out) }

// Delete takes the Worker away, with every page in it.
func (w Wrangler) Delete(ctx context.Context, dir string, s Site) error {
	done, err := s.configure(dir, nil)
	if err != nil {
		return err
	}
	_, err = w.Run(ctx, dir, "delete", "--name", s.Worker(), "--config", configFile)
	return errors.Join(err, done())
}
