package invoke

import (
	"errors"
	"os"
	"os/user"
	"strconv"
)

// HomeDir is Rust's std::env::home_dir on Unix (library/std/src/sys/paths/
// unix.rs), which native uses for every default below the home: HOME when it
// is set and not empty, otherwise the account's home directory from the user
// database. An empty HOME is not a home: joining a name to it would give a
// path under the working directory.
func HomeDir() (string, error) { return homeDir(LookupEnv, accountHomeDir) }

func homeDir(lookup func(string) (string, bool), account func() (string, error)) (string, error) {
	if home, _ := lookup("HOME"); home != "" {
		return home, nil
	}
	return account()
}

// accountHomeDir reads the invoking account's entry. A process under the
// private test guard never reads it: a test that empties HOME must not reach
// the account's real home.
func accountHomeDir() (string, error) {
	if _, guarded := LookupEnv(TmuxGuardEnv); guarded {
		return "", errors.New("the account home is not read under the test guard")
	}
	account, err := user.LookupId(strconv.Itoa(os.Getuid()))
	if err != nil {
		return "", err
	}
	if account.HomeDir == "" {
		return "", errors.New("the account has no home directory")
	}
	return account.HomeDir, nil
}
