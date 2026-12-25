package sharehost

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// Version is the only Wrangler that is run. Another one is a change to review.
const Version = "4.177.0"

// Wrangler reads who it acts for from these two. A login of Wrangler opens the
// whole account, so it is not used in their place.
const (
	TokenVariable   = "CLOUDFLARE_API_TOKEN"
	AccountVariable = "CLOUDFLARE_ACCOUNT_ID"
)

var (
	// ErrNode reports a computer without Node, or with one that is too old.
	ErrNode = errors.New("Node 22.19 or later with npx is not here")
	// ErrToken reports that there is no token to act with.
	ErrToken = errors.New("no Cloudflare token and account are given")
	// ErrMissing reports that the token finds no Worker of this name.
	ErrMissing = errors.New("the Worker is not there")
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
	{"CLOUDFLARE_API_KEY", ""}, {"CLOUDFLARE_EMAIL", ""}, // these would go before the token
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

// Reaches reports whether there is a token, and whether it finds the Worker. It
// is a person who makes the Worker: nothing here can take another one's place.
func (w Wrangler) Reaches(ctx context.Context, dir string, s Site) error {
	if os.Getenv(TokenVariable) == "" || os.Getenv(AccountVariable) == "" {
		return ErrToken
	}
	_, err := w.Run(ctx, dir, "deployments", "list", "--name", s.Worker(), "--json")
	if failed := (*Failed)(nil); errors.As(err, &failed) && notThere.MatchString(failed.Text) {
		return ErrMissing // This Worker does not exist on your account.
	}
	return err
}

// Deploy puts the program into the Worker. Cloudflare keeps the secrets that it does not name.
func (w Wrangler) Deploy(ctx context.Context, dir string, s Site, secrets map[string]string) error {
	done, err := s.configure(dir, secrets)
	if err != nil {
		return err
	}
	args := []string{"deploy", "--config", configFile}
	if len(secrets) > 0 {
		args = append(args, "--secrets-file", secretFile)
	}
	_, err = w.Run(ctx, dir, args...)
	return errors.Join(err, done())
}

// notThere are the codes for a Worker that the account does not have.
var notThere = regexp.MustCompile(`code: (10007|10090)\b`)
