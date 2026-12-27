package colabcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func membershipText(head colabmodel.PublicationHead) string {
	return fmt.Sprintf("revision %s · %.12s", head.Revision, head.StatementHash)
}

func (c *command) retentionReceipt(m serve.Management, head colabmodel.PublicationHead) error {
	return clistyle.WriteDetail(c.out, clistyle.Terminal{}, "COLAB", []clistyle.DetailField{
		{Label: "expected revision", Value: m.Revision},
		{Label: "membership", Value: membershipText(head)},
		{Label: "operation", Value: m.ID},
		{Label: "page", Value: m.Page},
	})
}

func (c *command) readRetention(catalog *colabstore.Catalog, id string) error {
	for _, p := range catalog.Pages {
		if p.ID != id {
			continue
		}
		var settings object
		if json.Unmarshal(readSettings(c.root), &settings) != nil {
			settings = nil
		}
		r := listRow(p, expiryDays(settings))
		head := colabmodel.PublicationHead{Revision: catalog.Revision, StatementHash: catalog.StatementHash}
		if c.json {
			return c.print(object{"membershipHead": head, "page": object{
				"pageId": id, "retentionDays": r.Retention, "lastUpdateAtMs": r.Updated,
				"lastActivityAtMs": r.Active, "archiveAfterDays": r.Days, "archiveAtMs": r.Due,
			}})
		}
		return c.printRetention(r, head, time.Now().UnixMilli())
	}
	return errors.New("COLAB_PAGE_NOT_FOUND")
}

func (r listedPage) archiveText(now int64) string {
	if r.Days == nil {
		return "never"
	}
	if r.Due == nil {
		unit := "days"
		if *r.Days == 1 {
			unit = "day"
		}
		return fmt.Sprintf("%d %s after last activity (none recorded yet)", *r.Days, unit)
	}
	if *r.Due <= now {
		return "due now"
	}
	remaining := *r.Due - now
	mark := ""
	if remaining <= 7*dayMS {
		mark = "◷ "
	}
	return mark + "in " + retentionInterval(remaining)
}

func (c *command) printRetention(r listedPage, head colabmodel.PublicationHead, now int64) error {
	const note = "Expiry never deletes your local copy."
	policy := "forever"
	if r.Retention != nil {
		policy = fmt.Sprintf("%d days", *r.Retention)
	}
	fields := []clistyle.DetailField{
		{Label: "membership", Value: membershipText(head)},
		{Label: "page", Value: r.ID},
		{Label: "retention", Value: policy},
	}
	if r.Updated != nil {
		fields = append(fields, clistyle.DetailField{Label: "last edit", Value: lastEditText(*r.Updated, now)})
	}
	if r.Active != nil {
		fields = append(fields, clistyle.DetailField{Label: "last activity", Value: lastEditText(*r.Active, now)})
	}
	fields = append(fields, clistyle.DetailField{Label: "auto-archive", Value: r.archiveText(now)})
	if err := clistyle.WriteDetail(c.out, clistyle.Terminal{}, "COLAB", fields); err != nil {
		return err
	}
	_, err := fmt.Fprintln(c.out, "  "+note)
	return err
}
