package colabcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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
				"expiresAtMs": r.Expires, "warnings": r.Warnings,
			}})
		}
		return c.printRetention(r, head, time.Now().UnixMilli())
	}
	return errors.New("COLAB_PAGE_NOT_FOUND")
}

func dueText(ms int64, what string) string {
	mark := ""
	if ms <= 7*dayMS {
		mark = "◷ "
	}
	return mark + what + "in " + retentionInterval(ms)
}

func (r listedPage) cloudExpiry(now int64) string {
	if r.Retention == nil {
		if r.Expires == nil {
			return "kept forever"
		}
		if *r.Expires <= now {
			return "kept forever here · not in the cloud"
		}
		return "kept forever here · " + dueText(*r.Expires-now, "cloud copy expires ")
	}
	if r.Expires == nil {
		if slices.Contains(r.Warnings, "not-in-cloud") {
			return "not in the cloud"
		}
		return "local only"
	}
	if *r.Expires <= now {
		return "not in the cloud"
	}
	return dueText(*r.Expires-now, "")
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
	return dueText(*r.Due-now, "")
}

func (c *command) printRetention(r listedPage, head colabmodel.PublicationHead, now int64) error {
	const note = "Expiry never deletes your local copy."
	policy := "forever"
	if r.Retention != nil {
		policy = fmt.Sprintf("%d days", *r.Retention)
	}
	expiry := r.cloudExpiry(now)
	fields := []clistyle.DetailField{
		{Label: "membership", Value: membershipText(head)},
		{Label: "page", Value: r.ID},
		{Label: "retention", Value: policy},
	}
	if r.Updated != nil {
		fields = append(fields, clistyle.DetailField{Label: "last edit", Value: lastEditText(*r.Updated, now)})
	}
	fields = append(fields, clistyle.DetailField{Label: "expiry", Value: expiry})
	if r.Active != nil {
		fields = append(fields, clistyle.DetailField{Label: "last activity", Value: lastEditText(*r.Active, now)})
	}
	fields = append(fields, clistyle.DetailField{Label: "auto-archive", Value: r.archiveText(now)})
	if err := clistyle.WriteDetail(c.out, clistyle.Terminal{}, "COLAB", fields); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(c.out, "  "+note); err != nil {
		return err
	}
	if slices.Contains(r.Warnings, "expires-soon") || r.Expires != nil && slices.Contains(r.Warnings, "not-in-cloud") {
		return clistyle.WriteWarning(c.stderr, clistyle.Terminal{}, r.ID+": "+expiry+" · "+note, "")
	}
	return nil
}
