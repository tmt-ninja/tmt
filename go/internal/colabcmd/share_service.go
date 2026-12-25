//go:build colabshare

package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
)

const (
	sharePort  = 7444
	shareUsage = `Usage: tmt colab share-service DIR [--port 7444] [--app-dir DIR]

Runs a Colab share service in this terminal, on this machine only. DIR holds all it has: the pages, the addresses, the files and the keys. One service uses a folder at a time.

Back it up with tmt colab backup FOLDER --service DIR, also while it runs. A service that starts from a backup has the addresses as they were then: one that you ended later is open again. tmt colab share ls PAGE lists it, and tmt colab share end PAGE ADDRESS ends it again.`
)

func init() { shareService = runShareService }

func runShareService(args []string, stdout, stderr io.Writer, app fs.FS) int {
	if len(args) == 0 || slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		fmt.Fprintln(stdout, shareUsage)
		return 0
	}
	if err := serveShares(args, stdout, app); err != nil {
		fmt.Fprintln(stderr, "COLAB_SHARE_SERVICE:", err)
		return 1
	}
	return 0
}

func parseShareService(args []string) (dir, appDir string, port int, err error) {
	port = sharePort
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "--port" || a == "--app-dir") && i+1 < len(args):
			i++
			if a == "--app-dir" {
				if appDir, err = filepath.Abs(args[i]); err != nil {
					return "", "", 0, err
				}
				continue
			}
			if port, err = strconv.Atoi(args[i]); err != nil || port < 0 || port > 65535 {
				return "", "", 0, errors.New("--port needs a number up to 65535")
			}
		case a != "" && a[0] != '-' && dir == "":
			dir = a
		default:
			return "", "", 0, errors.New(shareUsage)
		}
	}
	if dir == "" {
		return "", "", 0, errors.New(shareUsage)
	}
	return dir, appDir, port, nil
}

func serveShares(args []string, stdout io.Writer, embedded fs.FS) error {
	dir, appDir, port, err := parseShareService(args)
	if err != nil {
		return err
	}
	var stop atomic.Bool
	signals := extserve.RegisterSignals(&stop, false)
	defer signals.Close()
	ctx := signals.Context()
	if embedded != nil {
		embedded = commandAssets{embedded}
	}
	app, err := serve.SelectApp(appDir, embedded)
	if err != nil {
		return err
	}
	if app == nil {
		return errors.New("this build has no browser app")
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return err
	}
	s, err := serve.OpenShare(ctx, dir, exe, port, app)
	if err != nil {
		return err
	}
	s.Version = Version
	if err = announceShares(ctx, stdout, s); err != nil {
		return errors.Join(err, s.Close())
	}
	return s.Run(ctx)
}

func announceShares(ctx context.Context, w io.Writer, s *serve.ShareService) error {
	open, err := s.OpenAddresses(ctx)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Colab share service at %s\nOpen addresses: %d\nKey file for sharing: %s\n", s.Address(), open, s.KeyPath())
	return err
}
