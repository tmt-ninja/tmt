package cli

import (
	"context"
	"errors"
	"testing"
	"time"
)

// One look that fails neither hides what another one found nor passes for
// "nothing runs there".
func TestUntilNothingKeepsWhatItFound(t *testing.T) {
	const failed = "error"
	for name, test := range map[string]struct {
		looks []string // The last one repeats.
		want  string
	}{
		"nothing":                          {[]string{""}, ""},
		"a leftover that ends":             {[]string{"tmt (process 7)", "tmt (process 7)", ""}, ""},
		"a program that stays":             {[]string{"sleep (process 7)"}, "sleep (process 7)"},
		"the last look failed":             {[]string{"sleep (process 7)", failed}, "sleep (process 7)"},
		"the first look failed":            {[]string{failed, "sleep (process 7)"}, "sleep (process 7)"},
		"nothing after a look that failed": {[]string{failed, ""}, ""},
		"no look answers":                  {[]string{failed}, failed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 600*time.Millisecond)
			defer cancel()
			calls := 0
			got, err := untilNothing(ctx, 300*time.Millisecond, func() (string, error) {
				look := test.looks[min(calls, len(test.looks)-1)]
				calls++
				if look == failed {
					return "", errors.New("not read")
				}
				return look, nil
			})
			if err != nil {
				got = failed
			}
			if got != test.want {
				t.Errorf("answered %q (%v), want %q", got, err, test.want)
			}
		})
	}
}
