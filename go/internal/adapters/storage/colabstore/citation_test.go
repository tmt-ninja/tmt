package colabstore

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestACitationMustHoldEveryStatementThatConcernsThePage(t *testing.T) {
	a := &colabmodel.Authority{Head: colabmodel.StatementHead{Revision: 300}, PageHead: colabmodel.StatementHead{Revision: 42}}
	cert := colabmodel.Certificate{MembershipRevision: "43"}
	for _, c := range []struct {
		name, cited string
		pageHead    uint64
		want        error
	}{
		{"the log head", "300", 42, nil},
		{"the last one inside the window", "44", 42, nil},
		{"one past the window", "43", 42, ErrResync},
		{"older than a change to the page", "289", 290, ErrResync},
		{"that change itself", "290", 290, nil},
		{"before the writer was certified", "42", 42, ErrDenied},
		{"a revision the log does not have", "301", 42, ErrDenied},
		{"no revision", "0", 42, ErrDenied},
	} {
		a.PageHead.Revision = c.pageHead
		if err := admitCitation(a, cert, c.cited); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}
